package nas

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"wwfc/api"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/gamestats"
	"wwfc/logging"
	"wwfc/race"
	"wwfc/sake"

	"github.com/logrusorgru/aurora/v3"
)

var sakeHost = regexp.MustCompile(`(\.|^)sake\.(gs\.|gamespy\.com$)`)

var (
	serverName           string
	server, tlsServer    *http.Server
	payloadServerAddress string
)

var (
	authMux      = http.NewServeMux()
	dlsMux       = http.NewServeMux()
	sakeMux      = http.NewServeMux()
	gamestatsMux = http.NewServeMux()
	raceMux      = http.NewServeMux()
)

// maxAuthBodyBytes caps a request body to the nas./naswii. host (account, profanity, payload forms).
const maxAuthBodyBytes = 64 << 10

// AUD-05 (#266): every other request body is capped too (upstream race / Sake handlers read the whole body with
// io.ReadAll). Sake records of FFC are a few KB; /api/ admin uploads (package parts, tables) stay well under 4 MiB.
const maxBodyBytes = 1 << 20
const maxAPIBodyBytes = 4 << 20

var hostMuxes = map[*regexp.Regexp]*http.ServeMux{
	regexp.MustCompile(`^(nas|naswii)\.`):                         authMux,
	regexp.MustCompile(`^dls1\.`):                                 dlsMux,
	regexp.MustCompile(`(\.|^)gamestats2?\.(gs\.|gamespy\.com$)`): gamestatsMux,
	regexp.MustCompile(`(\.|^)sake\.(gs\.|gamespy\.com$)`):        sakeMux,
	regexp.MustCompile(`(\.|^)race\.(gs\.|gamespy\.com$)`):        raceMux,
}

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()
	serverName = config.ServerName
	address := *config.NASAddress + ":" + config.NASPort
	payloadServerAddress = config.PayloadServerAddress
	SetAllowedGameCodes(config.AllowedGameCodes) // AUD-05
	bootTagSecret = config.APISecret             // boot log player tags (dls_boot.go)

	if config.EnableHTTPS {
		go setupTLS(config)
	}

	// PvP result reports (dls action "result", dls_result.go) need the users table + match_results. The schema step
	// runs on its own unbounded pool (it may wait on a lock held by wwfc purge); the Nd actions (result, lbname) and
	// the abandon store use the bounded pool (ndDBBounds, dls.go).
	setupDB := database.Start(config)
	if err := setupDB.CreateMatchResultsTable(); err != nil {
		logging.Error("NAS", "match_results table:", err)
	}
	setupDB.Close()
	db := database.StartBounded(config, ndDBBounds)
	resultDB = &db
	lbNameDB = &db
	database.SetForfeitMinutes(config.ResultForfeitMinutes) // NET-35
	setupAbandon(&db)                                       // NET-35: first leaver of a match group, no report

	err := CacheProfanityFile()
	if err != nil {
		logging.Info("NAS", err)
	}

	server = newNASServer(address, http.HandlerFunc(handleRequest))

	authMux.HandleFunc("/ac", handleAuthAccountEndpoint)
	authMux.HandleFunc("/pr", handleAuthProfanityEndpoint)

	dlsMux.HandleFunc("/download", handleDownloadEndpoint)

	if payloadServerAddress != "" {
		// Forward the request to the payload server
		authMux.HandleFunc("/payload", forwardPayloadRequest)
		authMux.HandleFunc("/payload/", forwardPayloadRequest)
	} else {
		authMux.HandleFunc("/payload", handlePayloadRequest)
	}

	for i := 0; i <= 9; i++ {
		authMux.HandleFunc("/w"+strconv.Itoa(i), downloadStage1)
	}

	authMux.HandleFunc("/nastest.jsp", handleNASTest)

	http.HandleFunc("GET conntest.nintendowifi.net/", handleConnectionTest)

	api.RegisterHandlers(http.DefaultServeMux)
	sake.RegisterHandlers(sakeMux)
	race.RegisterHandlers(raceMux)
	gamestatsMux.HandleFunc("/", gamestats.HandleWebRequest)

	http.HandleFunc("/", handleUnknown)
	authMux.HandleFunc("/", handleUnknown)
	sakeMux.HandleFunc("/", handleUnknown)
	raceMux.HandleFunc("/", handleUnknown)

	go listenAndServe()
	if config.EnableHTTPS {
		tlsServer = &http.Server{
			Addr:         *config.NASAddressHTTPS + ":" + config.NASPortHTTPS,
			Handler:      server.Handler,
			IdleTimeout:  server.IdleTimeout,
			ReadTimeout:  server.ReadTimeout,
			WriteTimeout: server.WriteTimeout,
		}

		go func() {
			setupTLS(config)
			listenAndServeTLS()
		}()
	}
}

func Shutdown() {
	if server == nil {
		return
	}

	ctx, release := context.WithTimeout(context.Background(), 10*time.Second)
	defer release()

	err := server.Shutdown(ctx)
	if err != nil {
		logging.Error("NAS", "Error on HTTP shutdown:", err)
	}
}

func handleRequest(w http.ResponseWriter, r *http.Request) {
	// ROADMAP #69: per-IP limits for the game's HTTP traffic (the /api/ handlers have their own, admin = unlimited).
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		rule := ffclimit.NASRequest
		if sakeHost.MatchString(r.Host) {
			rule = ffclimit.SAKE
		}
		if !ffclimit.Allow(rule, ffclimit.IPOf(r.RemoteAddr)) {
			w.Header().Set("Retry-After", "5")
			replyHTTPError(w, http.StatusServiceUnavailable, "503 Service Unavailable")
			return
		}
	}

	if strings.HasPrefix(r.URL.Path, "/api/") {
		r.Body = http.MaxBytesReader(w, r.Body, maxAPIBodyBytes)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	}

	// Check for host-specific muxes
	for regex, mux := range hostMuxes {
		if regex.MatchString(r.Host) {
			if mux == authMux {
				// nas./naswii. only take small DWC forms (NET-16)
				r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
			}
			mux.ServeHTTP(w, r)
			return
		}
	}

	http.DefaultServeMux.ServeHTTP(w, r)
}

// NAS listener limits. ReadTimeout bounds the request read from accept (a client that dribbles its request is closed
// then), so an Nd answer (ndWriteDeadline from the handler start, dls.go) ends at most 20 s after accept.
var (
	nasReadTimeout  = 10 * time.Second
	nasIdleTimeout  = 20 * time.Second
	nasWriteTimeout = 30 * time.Second
)

func newNASServer(address string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:        address,
		Handler:     h,
		IdleTimeout: nasIdleTimeout,
		ReadTimeout: nasReadTimeout,
		// Code audit of release 2dcfbc3, tier 3 ("smaller/cheap" item): without this, a client that stops
		// reading its response (same failure mode A5 fixed for RPCFrontendPacket.SendPacket) can hold the
		// handler goroutine - and whatever it's holding, e.g. a download's open file - indefinitely. 30s is
		// comfortably above ReadTimeout and long enough for the slowest legitimate handler (an admin dashboard
		// doing several DB queries, or a stage1 payload download) to finish writing. The Nd actions set their own,
		// shorter deadline per request (ndWriteDeadline); the 980 KB patch page keeps this one.
		WriteTimeout: nasWriteTimeout,
	}
}

func getModuleName(r *http.Request) string {
	return "NAS:" + r.RemoteAddr
}

func replyHTTPError(w http.ResponseWriter, errorCode int, errorString string) {
	response := "<html>\n" +
		"<head><title>" + errorString + "</title></head>\n" +
		"<body>\n" +
		"<center><h1>" + errorString + "</h1></center>\n" +
		"<hr><center>" + serverName + "</center>\n" +
		"</body>\n" +
		"</html>\n"

	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("Content-Length", strconv.Itoa(len(response)))
	w.Header().Set("Connection", "close")
	w.Header().Set("Server", "Nintendo")
	w.WriteHeader(errorCode)
	_, _ = w.Write([]byte(response))
}

func handleUnknown(w http.ResponseWriter, r *http.Request) {
	logging.Info(getModuleName(r), "Unknown request:", aurora.Yellow(r.Method), aurora.Cyan(r.Host+r.URL.Path))
	replyHTTPError(w, http.StatusNotFound, "404 Not Found")
}

func handleNASTest(w http.ResponseWriter, r *http.Request) {
	response := "" +
		"<html>\n" +
		"<body>\n" +
		"</br>AuthServer is up</br> \n" +
		"\n" +
		"</body>\n" +
		"</html>\n"

	w.Header().Set("Content-Type", "text/html;charset=ISO-8859-1")
	w.Header().Set("Content-Length", strconv.Itoa(len(response)))
	w.Header().Set("Connection", "close")
	w.Header().Set("NODE", "authserver-service.authserver.svc.cluster.local")
	w.Header().Set("Server", "Nintendo")

	w.WriteHeader(200)
	_, _ = w.Write([]byte(response))
}
