package nas

import (
	"bufio"
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

var profanityFilePath = "./profanity.txt"

// profanityWords holds the lower-cased lines of profanity.txt (a set, NET-16); swapped atomically on reload.
var profanityWords atomic.Pointer[map[string]struct{}]
var profanityMutex sync.Mutex
var lastModTime time.Time
var lastSize int64 // batch 162: with the time, any other file counts as new, also an older one put back

// Caps for one /pr request (NET-16). DWC checks a handful of short names per call.
const (
	maxProfanityWordsBytes = 4096
	maxProfanityWordsCount = 64
	maxRefusedLogged       = 7 // names in one log line; a team is at most 7 names
)

var symbolEquivalences = map[rune]rune{
	'1': 'i',
	'0': 'o',
	'5': 's',
	'4': 'a',
	'3': 'e',
	'7': 't',
	'9': 'g',
	'2': 'z',
	'(': 'c',
}

func CacheProfanityFile() error {
	profanityMutex.Lock()
	defer profanityMutex.Unlock()

	fileInfo, err := os.Stat(profanityFilePath)
	if err != nil {
		return err
	}

	if sameProfanityFile(fileInfo) && profanityWords.Load() != nil {
		return nil
	}

	file, err := os.Open(profanityFilePath)
	if err != nil {
		return err
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	words := map[string]struct{}{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		if line == "" {
			continue
		}

		words[strings.ToLower(line)] = struct{}{}
	}

	if len(words) == 0 {
		profanityWords.Store(nil)
		return errors.New("the file '" + profanityFilePath + "' is empty")
	}

	profanityWords.Store(&words)
	lastModTime, lastSize = fileInfo.ModTime(), fileInfo.Size()
	return nil
}

func normalizeWord(word string) string {
	var normalized strings.Builder
	for _, char := range word {
		if equivalent, exists := symbolEquivalences[char]; exists {
			normalized.WriteRune(equivalent)
		} else {
			normalized.WriteRune(char)
		}
	}
	return normalized.String()
}

func IsBadWord(word string) (bool, error) {
	words, err := loadProfanityWords()
	if err != nil {
		return false, err
	}
	return isBadWordIn(words, word), nil
}

// loadProfanityWords returns the cached word set, reloading profanity.txt if it changed (one stat per call).
func loadProfanityWords() (map[string]struct{}, error) {
	if !isProfanityFileCached() {
		err := CacheProfanityFile()
		if err != nil {
			return nil, errors.New("the file '" + profanityFilePath + "' has not been cached")
		}
	}
	words := profanityWords.Load()
	if words == nil {
		return nil, errors.New("the file '" + profanityFilePath + "' has not been cached")
	}
	return *words, nil
}

func isBadWordIn(words map[string]struct{}, word string) bool {
	_, bad := words[strings.ToLower(normalizeWord(word))]
	return bad
}

// sameProfanityFile: fileInfo is the file read last. Under profanityMutex.
func sameProfanityFile(fileInfo os.FileInfo) bool {
	return fileInfo.ModTime().Equal(lastModTime) && fileInfo.Size() == lastSize
}

func isProfanityFileCached() bool {
	fileInfo, err := os.Stat(profanityFilePath)
	if err != nil {
		return false
	}
	profanityMutex.Lock()
	defer profanityMutex.Unlock()
	return profanityWords.Load() != nil && sameProfanityFile(fileInfo)
}

func handleAuthProfanityEndpoint(w http.ResponseWriter, r *http.Request) {
	form, err := parseAuthRequest(r)
	if err != nil {
		replyHTTPError(w, 400, "400 Bad Request")
		return
	}

	unitcd := form["unitcd"]
	var wordsEncoding string
	var wordsDefaultEncoding string
	if len(unitcd) != 1 || unitcd[0] != '0' {
		wordsEncoding = "UTF-16BE"
		wordsDefaultEncoding = "UTF-16BE"
	} else {
		wordsEncoding = "UTF-16LE"
		wordsDefaultEncoding = "UTF-16LE"
	}

	if wencValues, ok := form["wenc"]; ok {
		// parseAuthRequest already base64-decoded every form value
		wordsEncoding = string(wencValues)
	}

	if wordsEncoding != "UTF-8" && wordsEncoding != "UTF-16LE" && wordsEncoding != "UTF-16BE" {
		wordsEncoding = wordsDefaultEncoding
	}

	// It's okay for this to not exist/be valid, the real
	// server will just treat the missing input as a single
	// non-profane word
	wordsBytes := []byte{}
	if wordsValues, ok := form["words"]; ok {
		wordsBytes = wordsValues
	}

	// This field is entirely optional, unsure what
	// specifically it does. Adds extra data to the
	// reply, probably used for handling the word
	// list differently for different regions?
	var wordsRegion string
	if wordsRegionValues, ok := form["wregion"]; ok {
		wordsRegion = string(wordsRegionValues)
	}

	var words string
	switch wordsEncoding {
	case "UTF-8":
		words = string(wordsBytes)
	case "UTF-16LE":
		words = common.UTF16Decode(wordsBytes, binary.LittleEndian)
	case "UTF-16BE":
		words = common.UTF16Decode(wordsBytes, binary.BigEndian)
	}

	// TODO - Handle wtype? Unsure what this field does, seems to always be an empty string

	if len(words) > maxProfanityWordsBytes || strings.Count(words, "\t") >= maxProfanityWordsCount {
		logging.Warn(getModuleName(r), "Profanity check too large:", len(words), "bytes")
		replyHTTPError(w, 400, "400 Bad Request")
		return
	}

	badWords, _ := loadProfanityWords()
	var prwordsBuilder strings.Builder
	var refused []string // for the log, the first few
	for _, word := range strings.Split(words, "\t") {
		if isBadWordIn(badWords, word) {
			if len(refused) < maxRefusedLogged {
				refused = append(refused, logging.OneLine(word))
			}
			prwordsBuilder.WriteByte('1')
		} else {
			prwordsBuilder.WriteByte('0')
		}
	}
	prwords := prwordsBuilder.String()

	returncd := ""
	if strings.Contains(prwords, "1") {
		// Batch 131: the game only says that a team or vivosaur name is not permitted, not which one.
		logging.Info(getModuleName(r), "Name filter refused", aurora.Red(strings.Join(refused, ", ")).String(),
			"for", aurora.Cyan(logging.OneLine(string(form["userid"]))))
		returncd = "040"
	} else {
		returncd = "000"
	}

	reply := map[string]string{
		"returncd": returncd,
		"prwords":  prwords,
	}

	// "A" asks for every region; DS games (e.g. dental2ds, wregion "E") read prwords<region> for their own region
	if wordsRegion != "" {
		// TODO - The real server seems to handle the input words differently per region? These values are supposed to differ from prwords
		reply["prwordsA"] = prwords
		reply["prwordsC"] = prwords
		reply["prwordsE"] = prwords
		reply["prwordsJ"] = prwords
		reply["prwordsK"] = prwords
		reply["prwordsP"] = prwords
	}

	writeAuthResponse(w, reply)
}
