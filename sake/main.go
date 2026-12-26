package sake

import (
	"net/http"
	"strings"
	"wwfc/common"
	"wwfc/database"
)

var (
	db database.Connection
)

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()

	common.ReadGameList()

	setServedGames(config.AllowedGameCodes)

	// Start SQL
	db = database.Start(config)
}

// servedGames are the GameSpy names whose storage is served; nil = every game in game_list.tsv. Batch 95: the
// allowedGameCodes setting held for logins only, so an FFC login could use the storage of any other game.
var servedGames map[string]bool

// gameNamesByCode maps an allowedGameCodes entry to its GameSpy name. A list with any other code stays unrestricted.
var gameNamesByCode = map[string]string{"VDE": "dental2ds"}

func setServedGames(allowedGameCodes string) {
	served := map[string]bool{}
	for _, c := range strings.Split(allowedGameCodes, ",") {
		if c = strings.ToUpper(strings.TrimSpace(c)); c == "" {
			continue
		}
		name := ""
		for code, n := range gameNamesByCode {
			if strings.HasPrefix(c, code) {
				name = n
			}
		}
		if name == "" {
			served = nil
			break
		}
		served[name] = true
	}
	if len(served) == 0 {
		served = nil
	}
	servedGames = served
}

// GameServed is gameServed for the other storage service (gamestats).
func GameServed(name string) bool { return gameServed(name) }

func gameServed(name string) bool { return servedGames == nil || servedGames[name] }

func Shutdown() {
	db.Close()
}

func RegisterHandlers(mux *http.ServeMux) {
	mux.HandleFunc("POST /SakeStorageServer/StorageServer.asmx", handleStorageRequest)
	mux.HandleFunc("GET /SakeFileServer/download.aspx", handleFileDownloadRequest)
	mux.HandleFunc("POST /SakeFileServer/upload.aspx", handleFileUploadRequest)
	mux.HandleFunc("GET /SakeFileServer/ghostdownload.aspx", handleMarioKartWiiGhostDownloadRequest)
}
