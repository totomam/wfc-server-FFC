package logging

import (
	"errors"
	"io"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/logrusorgru/aurora/v3"
)

var (
	logDir = "./logs"
	// logLevel is read by every log call from many goroutines and set at startup (and by tests), so it is atomic
	// (batch 84 v2: a test changing it raced with a timer goroutine logging).
	logLevel atomic.Int32
)

func SetLevel(level int) {
	logLevel.Store(int32(level))
}

func level() int { return int(logLevel.Load()) }

func SetOutput(output string) error {
	switch output {
	case "None":
		log.SetOutput(io.Discard)
	case "StdOut":
		log.SetOutput(os.Stdout)
	case "StdOutAndFile":
		if err := os.MkdirAll(logDir, 0700); err != nil {
			return err
		}

		time := time.Now()
		logFilePath := time.Format(logDir + "/2006-01-02-15-04-05.log")

		file, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE, 0400)
		if err != nil {
			return err
		}

		log.SetOutput(io.MultiWriter(os.Stdout, &cappedWriter{w: file, left: maxFileBytes, next: func() (io.Writer, error) {
			_ = file.Close()
			if err := os.Rename(logFilePath, logFilePath+".old"); err != nil { // one full file is kept
				return nil, err
			}
			var err error
			file, err = os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
			return file, err
		}}))
	default:
		return errors.New("invalid output value provided")
	}

	return nil
}

// maxFileBytes: a log file that grows out of hand (batch 97: a busy month is under 10 MB) is set aside at this size and a new one
// is started (batch 169); the one before it goes.
const maxFileBytes = 200 << 20

type cappedWriter struct {
	w    io.Writer
	left int64
	next func() (io.Writer, error) // starts the next file (nil = none: the log ends)
}

// Write never fails once full: an error would end the journal's copy of the line too. log holds its lock around it.
func (c *cappedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > c.left && c.next != nil {
		if w, err := c.next(); err == nil {
			c.w, c.left = w, maxFileBytes
		} else {
			c.next = nil
		}
	}
	if int64(len(p)) > c.left {
		if c.left > 0 {
			c.left = 0
			_, _ = c.w.Write([]byte("log file full; see the journal\n"))
		}
		return len(p), nil
	}
	c.left -= int64(len(p))
	return c.w.Write(p)
}

func Notice(module string, arguments ...any) {
	if level() < 1 {
		return
	}

	log.Printf(aurora.BrightGreen("N[%s]").String()+": %s", safeText(module, maxArgument), line(arguments))
}

func Error(module string, arguments ...any) {
	if level() < 2 {
		return
	}

	log.Printf(aurora.BrightRed("E[%s]").String()+": %s", safeText(module, maxArgument), line(arguments))
}

func Warn(module string, arguments ...any) {
	if level() < 3 {
		return
	}

	log.Printf(aurora.BrightYellow("W[%s]").String()+": %s", safeText(module, maxArgument), line(arguments))
}

func Info(module string, arguments ...any) {
	if level() < 4 {
		return
	}

	log.Printf(aurora.BrightCyan("I[%s]").String()+": %s", safeText(module, maxArgument), line(arguments))
}

func Debug(module string, arguments ...any) {
	if level() < 5 {
		return
	}

	log.Printf(aurora.BrightBlack("D[%s]").String()+": %s", safeText(module, maxArgument), line(arguments))
}
