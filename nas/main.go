package nas

import (
	"context"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"wwfc/api"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/ffclockdown"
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
	ffclockdown.Set(config.LockdownNewConsoles)  // A8 emergency switch (ffclockdown)
	bootTagSecret = config.APISecret             // boot log player tags (dls_boot.go)

	// PvP result reports (dls action "result", dls_result.go) need the users table + match_results. The schema step
	// runs once on its own pool (MigrateTimeout; lock_timeout 4 s from the role); the Nd actions (result, lbname) and
	// the abandon store use the bounded pool (ndDBBounds, dls.go).
	setupDB := database.Start(config)
	if err := setupDB.CreateMatchResultsTable(); err != nil {
		logging.Error("NAS", "match_results table:", err)
	}
	if err := setupDB.CreateStage0SeenTable(); err != nil { // dls_stage0_seen.go; also in UpdateTables (GPCM)
		logging.Error("NAS", "ffc_stage0_seen table:", err)
	}
	setupDB.Close()
	db := database.StartBounded(config, ndDBBounds)
	resultDB = &db
	lbNameDB = &db
	lockdownDB = &db
	stage0DB = &db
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

	api.PlayBadWord = IsBadWord // batch 173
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

			MaxHeaderBytes: server.MaxHeaderBytes,
		}

		go func() {
			setupTLS(config) // once: it also starts the 24 h key re-read loop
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
	// The game's own host names have their own handlers; the /api/ paths belong to the others.
	var hostMux *http.ServeMux
	for regex, mux := range hostMuxes {
		if regex.MatchString(r.Host) {
			hostMux = mux
			break
		}
	}
	isAPI := hostMux == nil && strings.HasPrefix(r.URL.Path, "/api/")

	// ROADMAP #69: per-IP limits for the game's HTTP traffic (the /api/ handlers have their own, admin = unlimited).
	if !isAPI {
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

	if isAPI && strings.HasPrefix(r.URL.Path, api.VideoUploadPath) {
		r.Body = http.MaxBytesReader(w, r.Body, api.VideoPieceMax) // batch 178: signed, streamed to a file
	} else if isAPI {
		r.Body = http.MaxBytesReader(w, r.Body, maxAPIBodyBytes)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	}

	if hostMux != nil {
		if hostMux == authMux {
			// nas./naswii. only take small DWC forms (NET-16)
			r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		}
		hostMux.ServeHTTP(w, r)
		return
	}

	http.DefaultServeMux.ServeHTTP(w, r)
}

// NAS listener limits. ReadTimeout bounds the request read from accept (a client that dribbles its request is closed
// then), so an Nd answer (ndWriteDeadline from the handler start, dls.go) ends at most 20 s after accept.
var (
	nasReadTimeout  = 10 * time.Second
	nasIdleTimeout  = 20 * time.Second
	nasWriteTimeout = 10 * time.Second
)

// nasMaxHeaderBytes bounds the header of one request (a console sends under 1 KB).
const nasMaxHeaderBytes = 16 << 10

func newNASServer(address string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:        address,
		Handler:     h,
		IdleTimeout: nasIdleTimeout,
		ReadTimeout: nasReadTimeout,
		// Every request answers or is closed within 10 s of its read (ops audit 2026-12-02, SEC-144 server side;
		// was 30 s): a client that stops reading can't hold a handler, and a slow handler can't hold a console.
		// Handlers stay inside it: database calls are bounded by database.DefaultCallTimeout (9 s), the Nd
		// actions answer within 9 s of the handler start (ndWriteDeadline, dls.go). Two long transfers
		// set their own per-request deadline: the 980 KB /ffc/patch download (api/ffc_patch.go ffcPatchWriteTimeout) and long
		// Team Plaza answers (sake/storage.go longAnswerTimeout).
		WriteTimeout: nasWriteTimeout,

		MaxHeaderBytes: nasMaxHeaderBytes,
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

// isStartPage: a browser asks for the bare address of the server (batch 145). The consoles always ask for a host by name.
func isStartPage(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/" || r.URL.Path == "/ffc" || r.URL.Path == "/ffc/") && net.ParseIP(host) != nil
}

func handleUnknown(w http.ResponseWriter, r *http.Request) {
	if isStartPage(r) {
		http.Redirect(w, r, "/ffc/crossplay", http.StatusFound)
		return
	}
	logging.Debug(getModuleName(r), "Unknown request:", aurora.Yellow(r.Method), aurora.Cyan(r.Host+r.URL.Path))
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
