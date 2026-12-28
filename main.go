package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"wwfc/api"
	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/connlimit"
	"wwfc/database"
	"wwfc/editor"
	"wwfc/ffccollect"
	"wwfc/ffcedit"
	"wwfc/ffchold"
	"wwfc/ffclimit"
	"wwfc/ffcplay"
	"wwfc/ffcresults"
	"wwfc/gamestats"
	"wwfc/gpcm"
	"wwfc/gpsp"
	"wwfc/logging"
	"wwfc/nas"
	"wwfc/natneg"
	"wwfc/qr2"
	"wwfc/race"
	"wwfc/relay"
	"wwfc/sake"
	"wwfc/sendqueue"
	"wwfc/serverbrowser"

	"github.com/logrusorgru/aurora/v3"
)

// config is loaded in main, after the offline commands below (they need no config.xml).
var config common.Config

func main() {
	if code, ok := cliMain(os.Args[1:], os.Stdin, os.Stdout); ok {
		os.Exit(code)
	}
	config = common.GetConfig()
	logging.SetLevel(*config.LogLevel)

	args := os.Args[1:]

	// Separate frontend and backend into two separate processes.
	// This is to allow restarting the backend without closing all connections.
	noSignal := false
	noReload := false

	if len(args) > 1 {
		for _, arg := range args[1:] {
			switch arg {
			case "--nosignal":
				noSignal = true
			case "--noreload":
				noReload = true
			}
		}
	}

	// "purge [days]": clear personal data older than the retention period and exit (NET-22; run daily by cron).
	if len(args) > 0 && args[0] == "purge" {
		os.Exit(purgeMain(args[1:]))
	}

	// "delete-console-check <profile id>": the console's row in ffc_console_checks, when a player asks for deletion.
	if len(args) > 0 && args[0] == "delete-console-check" {
		os.Exit(deleteConsoleCheckMain(args[1:]))
	}

	// Batch 89: "import-battle-results [-dir DIR] [FILE.summary.json ...]": the replay results job's per-battle results
	// into ffc_battle_results (ffcresults; shadow data), then exit.
	if len(args) > 0 && args[0] == "import-battle-results" {
		os.Exit(importBattleResultsMain(args[1:], os.Stdout))
	}

	// Batch 178: "replay-videos list | take | give-up" (replay_videos_cli.go), then exit.
	if len(args) > 0 && args[0] == "replay-videos" {
		os.Exit(replayVideosMain(args[1:], "http://127.0.0.1:"+config.NASPort, config.APISecret, os.Stdout))
	}

	// Start the backend instead of the frontend if the first argument is "backend"
	if len(args) > 0 && args[0] == "backend" {
		backendMain(noSignal, noReload)
	} else {
		frontendMain(noSignal, len(args) > 0 && args[0] == "frontend")
	}
}

func purgeLogins(db database.Connection) int {
	n, err := db.PurgeLoginHistory()
	if err != nil {
		fmt.Fprintln(os.Stderr, "purge: login history:", err)
		return 1
	}
	fmt.Printf("purge: login history older than %d days: %d rows deleted\n", database.LoginHistoryDays, n)
	return 0
}

func purgeNetHistory(db database.Connection) int {
	n, err := db.PurgeNetHistory()
	if err != nil && strings.Contains(err.Error(), "42P01") { // the server hasn't created the table yet
		fmt.Println("purge: ffc_net_history doesn't exist yet (created at the next server start)")
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "purge: ffc_net_history:", err)
		return 1
	}
	fmt.Printf("purge: network history older than %d days: %d rows deleted\n", database.NetHistoryDays, n)
	return 0
}

func purgeMain(args []string) int {
	days := *config.PersonalDataRetentionDays
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "usage: wwfc purge [days]")
			return 2
		}
		days = n
	}
	db := database.Start(config)
	defer db.Close()
	if days <= 0 {
		fmt.Println("purge: personalDataRetentionDays <= 0, only the login and network history is purged")
		return max(purgeLogins(db), purgeNetHistory(db))
	}
	// No schema DDL here (ops review 2026-12-03): under the role's lock_timeout 4 s it could fail and stop the purge.
	// The server's own start-up migration creates the columns; until the server has run once after an upgrade, a
	// missing column makes that table's step fail with a clear error.
	r, err := db.PurgePersonalData(days)
	if err != nil { // the other tables were still purged (counts below)
		fmt.Fprintln(os.Stderr, "purge:", err)
	}
	fmt.Printf("purge: IP addresses older than %d days: users %d, events %d, ffc_restore_requests %d rows cleared\n",
		days, r.Users, r.Events, r.RestoreRequests)
	// Batch 47: the 30-day network history has its own fixed window (database.NetHistoryDays).
	netCode := max(purgeLogins(db), purgeNetHistory(db))
	k, kerr := db.PurgeConsoleChecks(days)
	if kerr != nil && strings.Contains(kerr.Error(), "42P01") {
		kerr = nil // the server creates the table at its next start
	} else if kerr != nil {
		fmt.Fprintln(os.Stderr, "purge: ffc_console_checks:", kerr)
	} else {
		fmt.Printf("purge: console checks not seen for %d days: %d rows deleted\n", days, k)
	}
	if err != nil || netCode != 0 || kerr != nil {
		return 1
	}
	return 0
}

// deleteConsoleCheckMain deletes the check row of the console a profile belongs to. The console's next login starts a
// new row.
func deleteConsoleCheckMain(args []string) int {
	var pid uint64
	var err error
	if len(args) == 1 {
		pid, err = strconv.ParseUint(args[0], 10, 32)
	}
	if len(args) != 1 || err != nil || pid == 0 {
		fmt.Fprintln(os.Stderr, "usage: wwfc delete-console-check <profile id>")
		return 2
	}
	db := database.Start(config)
	defer db.Close()
	n, err := db.DeleteConsoleCheck(uint32(pid))
	if err != nil {
		fmt.Fprintln(os.Stderr, "delete-console-check:", err)
		return 1
	}
	fmt.Printf("delete-console-check: profile %d: %d rows deleted\n", pid, n)
	return 0
}

// importBattleResultsMain imports replay summaries (batch 89). Like purge, no schema DDL: until the server has started
// once after the upgrade, the missing table makes every file fail with a clear error. Exit 1 if any file failed.
func importBattleResultsMain(args []string, out io.Writer) int {
	paths, code := importBattleResultsArgs(args, out)
	if code >= 0 {
		return code
	}
	db := database.Start(config)
	defer db.Close()
	n := ffcresults.Import(&db, paths, out, time.Now())
	fmt.Fprintf(out, "import-battle-results: %d files, %d battles (%d new or changed), %d linked to a battle session, %d battle bot records skipped, %d without battles, %d failed\n",
		n.Files, n.Battles, n.Changed, n.Linked, n.SkippedBot, n.SkippedEmpty, n.Failed)
	if n.Failed > 0 {
		return 1
	}
	return 0
}

// importBattleResultsArgs parses the command's arguments into summary files; code >= 0 = exit now with it.
func importBattleResultsArgs(args []string, out io.Writer) (paths []string, code int) {
	fs := flag.NewFlagSet("import-battle-results", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "", "import every *.summary.json in this directory")
	if err := fs.Parse(args); err != nil || (*dir == "" && fs.NArg() == 0) {
		fmt.Fprintln(out, "usage: wwfc import-battle-results [-dir DIR] [FILE.summary.json ...]")
		return nil, 2
	}
	if *dir != "" {
		fsd, err := ffcresults.SummaryFiles(*dir)
		if err != nil {
			fmt.Fprintln(out, "import-battle-results:", err)
			return nil, 2
		}
		paths = append(paths, fsd...)
	}
	paths = append(paths, fs.Args()...)
	if len(paths) == 0 {
		fmt.Fprintln(out, "import-battle-results: nothing to import")
		return nil, 0
	}
	return paths, -1
}

// cliMain runs the offline commands, which need no config.xml:
//
//	wwfc -ffco-check FILE -catalog PATH   would the console apply this overlay? ("OK n" / "REFUSED: reason", exit 0 / 1)
//	wwfc -editor-passwd FILE              set the balance editor password (argon2id hash, 0600; run it as the
//	                                      service user, e.g. sudo -u wwfc /path/wwfc -editor-passwd FILE)
//
// ok = false: not an offline command (normal server start).
func cliMain(args []string, stdin *os.File, out io.Writer) (code int, ok bool) {
	if len(args) > 1 && args[0] == "replay-videos" && args[1] == "list" { // reads one file (replay_videos_cli.go)
		return replayVideosMain(args[1:], "", "", out), true
	}
	if len(args) == 0 || (args[0] != "-ffco-check" && args[0] != "-editor-passwd") {
		return 0, false
	}
	fs := flag.NewFlagSet("wwfc", flag.ContinueOnError)
	fs.SetOutput(out)
	check := fs.String("ffco-check", "", "FFCO overlay file to check")
	catalog := fs.String("catalog", "", "base catalog (VDEE[.<mode>].base.json)")
	passwd := fs.String("editor-passwd", "", "balance editor password hash file to write")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(out, "usage: wwfc -ffco-check FILE -catalog PATH | wwfc -editor-passwd FILE")
		return 2, true
	}
	if *passwd != "" {
		return editor.PasswdMain(*passwd, stdin, out), true
	}
	return ffcedit.CheckMain(*check, *catalog, out), true
}

type RPCPacket struct {
	Server  string
	Index   uint64
	Address string
	Data    []byte
	// RTTBucket (batch 37): on the GPCM \login\ packet only, the connection's TCP round-trip time as a bucket
	// (rttBucket), for the logged_in event. Never the address or the raw time. Empty from an older frontend.
	RTTBucket string
}

func connectAndLogEvent(eventType string, data map[string]any) {
	var db database.Connection
	defer db.Close()
	defer logging.EventSynced(eventType, data)
	db = database.Start(config)
	db.RegisterEvents(config, []string{eventType})
}

// startReasonFile (batch 37, deploy markers): an optional one-line reason for this start, written by ops before a
// restart (e.g. "batch 37 install"). Read once at backend start, then removed, so a later crash restart has none.
const (
	startReasonFile   = "state/start_reason"
	startReasonMaxLen = 120
)

// backendStartedData is the backend_started event's data: the running release commit and, when ops left one in
// startReasonFile, the reason (printable ASCII only, cut to startReasonMaxLen).
func backendStartedData(reasonPath string) map[string]any {
	data := map[string]any{"commit": api.BuildRevision()}
	raw, err := os.ReadFile(reasonPath)
	if err != nil {
		return data
	}
	_ = os.Remove(reasonPath)
	var b strings.Builder
	for _, r := range strings.TrimSpace(string(raw)) {
		if b.Len() >= startReasonMaxLen {
			break
		}
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r >= 0x20 && r < 0x7f:
			b.WriteRune(r)
		}
	}
	if reason := strings.TrimSpace(b.String()); reason != "" {
		data["reason"] = reason
	}
	return data
}

// backendMain starts all the servers and creates an RPC server to communicate with the frontend
func backendMain(noSignal, noReload bool) {
	config.RegisterWebhooks()

	err := os.Mkdir("state", 0755)
	if err != nil && !os.IsExist(err) {
		panic(err)
	}

	sigExit := make(chan os.Signal, 1)
	signal.Notify(sigExit, syscall.SIGINT, syscall.SIGTERM)

	if err := logging.SetOutput(config.LogOutput); err != nil {
		logging.Error("BACKEND", err)
	}

	common.ShouldNotError(rpc.Register(&RPCPacket{}))

	address := config.BackendAddress

	l, err := net.Listen("tcp", address)
	if err != nil {
		logging.Error("BACKEND", "Failed to listen on", aurora.BrightCyan(address))
		panic(err)
	}

	common.ConnectFrontend()

	uuid := ""
	if !noReload {
		uuid = loadUuidFile()
	}

	reload, err := common.VerifyState(uuid)
	common.ShouldNotError(err)

	wg := &sync.WaitGroup{}
	if err := common.LoadLoginTicketKey("state/login_ticket.key"); err != nil {
		logging.Error("BACKEND", "Login tickets will not outlive this run:", err)
	}

	gamestats.GameServed = sake.GameServed
	actions := []func(bool){nas.StartServer, gpcm.StartServer, qr2.StartServer, gpsp.StartServer, serverbrowser.StartServer, race.StartServer, sake.StartServer, natneg.StartServer, api.StartServer, gamestats.StartServer, editor.StartServer}
	wg.Add(len(actions))
	for _, action := range actions {
		go func(ac func(bool)) {
			defer wg.Done()
			ac(reload)
		}(action)
	}

	// Wait for all servers to start
	wg.Wait()

	// Batch 91 (ops review of 90): the battle bot's AI self-test starts with the server (it runs only while
	// battle_bot is on), so the first player is never refused while a first test runs, and a broken AI shows in the
	// log at startup rather than at the first reservation.
	battlebot.StartSelfTest()

	// Log via event that the backend has started
	// Batch 37: with the release commit and an optional ops reason (deploy markers for the dashboard).
	go connectAndLogEvent("backend_started", backendStartedData(startReasonFile))

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				logging.Error("BACKEND", "Failed to accept connection on", aurora.BrightCyan(address), ":", err)
				time.Sleep(acceptErrorBackoff)
				continue
			}

			go rpc.ServeConn(conn)
		}
	}()

	logging.Notice("BACKEND", "Listening on", aurora.BrightCyan(address))

	common.ShouldNotError(common.Ready())

	// Wait for a signal to shutdown
	<-sigExit

	if noSignal {
		select {}
	}

	// Release held server-browser answers and RESERVATIONs before the frontend waits for in-flight requests
	// (ops review S2); the frontend's ShutdownBackend also asks for this via RPCPacket.ReleaseHolds.
	ffchold.Stop()

	stateUuid, err := common.Shutdown()
	common.ShouldNotError(err)

	common.ShouldNotError((&RPCPacket{}).Shutdown(stateUuid, &struct{}{}))
}

func loadUuidFile() string {
	stateFile, err := os.Open("state/uuid.txt")
	if err != nil {
		return ""
	}

	defer func() {
		common.ShouldNotError(stateFile.Close())
	}()

	uuid, err := io.ReadAll(stateFile)
	if err != nil {
		logging.Error("BACKEND", "Failed to read state file:", err)
		return ""
	}

	return string(uuid)
}

// recoverRPCMethod logs and swallows a panic in an RPC method body (audit fix): net/rpc invokes every call in
// its own goroutine with no recover of its own, so one bad packet reaching any of these - all ultimately driven
// by untrusted client data forwarded from the frontend - would otherwise take the whole process down. The RPC
// call itself just returns its zero-value reply, which net/rpc's caller already has to tolerate for any other
// transport error.
func recoverRPCMethod(method string) {
	if r := recover(); r != nil {
		logging.Error("RPC", "Recovered from panic in", aurora.Cyan(method), ":", r)
	}
}

// RPCPacket.NewConnection is called by the frontend to notify the backend of a new connection
func (r *RPCPacket) NewConnection(args RPCPacket, _ *struct{}) error {
	defer recoverRPCMethod("RPCPacket.NewConnection")

	switch args.Server {
	case "serverbrowser":
		serverbrowser.NewConnection(args.Index, args.Address)
	case "gpcm":
		gpcm.NewConnection(args.Index, args.Address)
	case "gpsp":
		gpsp.NewConnection(args.Index, args.Address)
	case "gamestats":
		gamestats.NewConnection(args.Index, args.Address)
	}

	return nil
}

// RPCPacket.HandlePacket is called by the frontend to forward a packet to the backend
func (r *RPCPacket) HandlePacket(args RPCPacket, _ *struct{}) error {
	defer recoverRPCMethod("RPCPacket.HandlePacket")

	switch args.Server {
	case "serverbrowser":
		serverbrowser.HandlePacket(args.Index, args.Data, args.Address)
	case "gpcm":
		if args.RTTBucket != "" {
			gpcm.NoteLoginRTT(args.Index, args.RTTBucket)
		}
		gpcm.HandlePacket(args.Index, args.Data)
	case "gpsp":
		gpsp.HandlePacket(args.Index, args.Data)
	case "gamestats":
		gamestats.HandlePacket(args.Index, args.Data)
	}

	return nil
}

// RPCPacket.closeConnection is called by the frontend to notify the backend of a closed connection
func (r *RPCPacket) CloseConnection(args RPCPacket, _ *struct{}) error {
	defer recoverRPCMethod("RPCPacket.CloseConnection")

	switch args.Server {
	case "serverbrowser":
		serverbrowser.CloseConnection(args.Index)
	case "gpcm":
		gpcm.CloseConnection(args.Index)
	case "gpsp":
		gpsp.CloseConnection(args.Index)
	case "gamestats":
		gamestats.CloseConnection(args.Index)
	}

	return nil
}

// releaseHoldsDrainMax bounds how long RPCPacket.ReleaseHolds waits for released holds to return, and
// releaseHoldsCallMax how long the frontend waits for that call (an older backend without the method answers with
// an error at once).
const (
	releaseHoldsDrainMax = 1 * time.Second
	releaseHoldsCallMax  = 2 * time.Second
)

// RPCPacket.ReleaseHolds is called by the frontend at the start of a backend shutdown / reload, before it waits
// for in-flight requests: it ends every server-side hold (held Battle with Anyone answers, held friend-match
// RESERVATIONs) so they answer now instead of at their caps, and waits briefly for them to return. Reply = holds
// still in progress when it gave up.
func (r *RPCPacket) ReleaseHolds(_ struct{}, left *int64) error {
	defer recoverRPCMethod("RPCPacket.ReleaseHolds")
	*left = ffchold.StopAndDrain(releaseHoldsDrainMax)
	return nil
}

// releaseBackendHolds asks the backend to release its holds (see RPCPacket.ReleaseHolds), so they answer now
// instead of at their caps. (Their answers no longer need rpcMutex: SendPacket takes connMutex.)
func releaseBackendHolds(client *rpc.Client) {
	if client == nil {
		return
	}
	var left int64
	call := client.Go("RPCPacket.ReleaseHolds", struct{}{}, &left, make(chan *rpc.Call, 1))
	select {
	case <-call.Done:
		if call.Error != nil {
			logging.Warn("FRONTEND", "Backend could not release held requests:", call.Error)
		} else if left > 0 {
			logging.Warn("FRONTEND", "Backend still has", aurora.Cyan(left), "held requests after release")
		}
	case <-time.After(releaseHoldsCallMax):
		logging.Warn("FRONTEND", "Backend did not answer the hold release in time")
	}
}

// saveBeforeExit (batch 97) keeps what only the running server knows when it stops without handing over to a new
// backend, as every restart of the service does: open battles, playtime, counters, and the records of relayed matches.
func saveBeforeExit() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, save := range []func(){relay.Shutdown, ffcplay.Shutdown, ffccollect.Shutdown} {
			func() {
				defer func() {
					if r := recover(); r != nil {
						logging.Error("BACKEND", "Panic while saving before exit:", r)
					}
				}()
				save()
			}()
		}
	}()
	select {
	case <-done:
	case <-time.After(saveBeforeExitMax):
		logging.Warn("BACKEND", "Not everything was saved before exit")
	}
}

const saveBeforeExitMax = 10 * time.Second

// RPCPacket.Shutdown is called by the frontend to shutdown the backend
func (r *RPCPacket) Shutdown(stateUuid string, _ *struct{}) error {
	defer recoverRPCMethod("RPCPacket.Shutdown")

	if stateUuid == "" {
		saveBeforeExit()
		os.Exit(0)
		return nil
	}

	wg := &sync.WaitGroup{}
	actions := []func(){nas.Shutdown, gpcm.Shutdown, qr2.Shutdown, gpsp.Shutdown, serverbrowser.Shutdown, race.Shutdown, sake.Shutdown, natneg.Shutdown, api.Shutdown, gamestats.Shutdown, editor.Shutdown}
	wg.Add(len(actions))
	for _, action := range actions {
		go func(ac func()) {
			defer wg.Done()
			ac()
		}(action)
	}

	wg.Wait()

	stateFile, err := os.OpenFile("state/uuid.txt", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		panic(err)
	}

	_, err = stateFile.WriteString(stateUuid)
	if err != nil {
		panic(err)
	}

	err = stateFile.Close()
	if err != nil {
		panic(err)
	}

	connectAndLogEvent("backend_stopped", map[string]any{})

	os.Exit(0)
	return nil
}

type serverInfo struct {
	rpcName  string
	protocol string
	port     int
}

type RPCFrontendPacket struct {
	Server string
	Index  uint64
	Data   []byte
}

var (
	rpcClient *rpc.Client

	// This mutex could be locked for a very long time, don't use deadlock detection
	rpcMutex   sync.Mutex
	rpcWaiting atomic.Bool

	rpcBusyCount sync.WaitGroup
	backendReady = make(chan struct{})
	frontendUuid string

	// connMutex guards connections. It is separate from rpcMutex on purpose: a backend reload holds rpcMutex while
	// it waits for in-flight requests (rpcBusyCount), and those requests answer through SendPacket /
	// CloseConnection, which must not need rpcMutex or the two wait on each other forever. Lock order: rpcMutex,
	// then connMutex; never the other way round.
	connMutex   sync.Mutex
	connections = map[string]map[uint64]*net.Conn{}

	integrated = false
)

// Code audit of release 2dcfbc3, tier 1 item 4: connection limits on the game TCP ports (serverbrowser, gpcm,
// gpsp, gamestats all go through frontendListen/handleConnection below). The per-(server, IP) concurrent cap
// itself lives in wwfc/connlimit, not here - a standalone, config-free package specifically so that logic can
// be unit-tested, since package main panics on init without a live config.xml present.
const (
	// gameConnPreLoginReadTimeout: a fresh connection gets this long to send its first byte at all - any real
	// client starts talking almost immediately, so a connection opened and then left idle (deliberately, or by
	// a dead/stalled client) ties up a goroutine and a file descriptor for no reason past this point.
	// Review of 975a919: 60 s rather than 30, headroom for a DS on a slow access point or a long NAS round
	// trip before the first GP message.
	gameConnPreLoginReadTimeout = 60 * time.Second
	// gameConnReadTimeout: once a connection has sent at least one byte, its deadline is refreshed to this on
	// every read - long enough for normal keepalive gaps, short enough that a connection that goes silent
	// without closing still gets reaped within a bounded time.
	// Review of 975a919: 15 minutes rather than 5 - GP keepalives can be minutes apart while a player sits in a
	// menu, and reaping a live session there drops them offline for no reason.
	gameConnReadTimeout = 15 * time.Minute

	// acceptErrorBackoff: a short pause after a failed Accept, in every Accept loop in this file - without it,
	// a listener that starts failing every Accept (fd exhaustion is the usual cause) spins the CPU at 100% in a
	// tight retry loop instead of just waiting out a transient condition.
	acceptErrorBackoff = 100 * time.Millisecond
)

// frontendMain starts the backend process and communicates with it using RPC
func frontendMain(noSignal, noBackend bool) {
	rpcWaiting.Store(false)

	integrated = !noBackend

	sigExit := make(chan os.Signal, 1)
	signal.Notify(sigExit, syscall.SIGINT, syscall.SIGTERM)

	// Don't allow the frontend to output to a file (there's no reason to)
	logOutput := config.LogOutput
	if logOutput == "StdOutAndFile" {
		logOutput = "StdOut"
	}

	if err := logging.SetOutput(logOutput); err != nil {
		logging.Error("FRONTEND", err)
	}

	rpcMutex.Lock()

	startFrontendServer()

	if !noBackend {
		go startBackendProcess(false, true)
	} else {
		go waitForBackend()
	}

	// Code audit of release 2dcfbc3, tier 1 item 3: "tcp4", not "tcp" - DS/Wii WFC clients are IPv4-only, and a
	// dual-stack "tcp" socket could accept a connection from a real IPv6 peer; serverbrowser/server.go's own
	// common.IPFormatToInt callers panic on anything but "a.b.c.d:port". frontendListen's own protocol == "tcp"
	// check (for TCP keepalive) accepts "tcp4" too below, so switching here doesn't silently skip that.
	servers := []serverInfo{
		{rpcName: "serverbrowser", protocol: "tcp4", port: 28910},
		{rpcName: "gpcm", protocol: "tcp4", port: 29900},
		{rpcName: "gpsp", protocol: "tcp4", port: 29901},
		{rpcName: "gamestats", protocol: "tcp4", port: 29920},
	}

	for _, server := range servers {
		connections[server.rpcName] = map[uint64]*net.Conn{}
		go frontendListen(server)
	}

	// Wait for a signal to shutdown
	<-sigExit

	if noSignal {
		select {}
	}
	stopBackendOnPurpose()

	// If we're waiting for the backend to connect, then don't try to lock the
	// mutex because it's never going to unlock
	if rpcWaiting.Load() {
		logging.Notice("FRONTEND", "Backend rpcClient is not connected")
		return
	}

	rpcMutex.Lock()
	if rpcClient == nil {
		logging.Notice("FRONTEND", "Backend rpcClient is not connected")
		rpcMutex.Unlock()
		return
	}
	rpcMutex.Unlock()

	logging.Notice("FRONTEND", "Sending RPCPacket.Shutdown")
	if err := rpcClient.Call("RPCPacket.Shutdown", "", nil); err != nil {
		if backendGoneOnShutdown(err) {
			// The backend exits as soon as it takes the Shutdown call, so the reply is often cut off.
			logging.Notice("FRONTEND", "Backend closed the connection on shutdown")
		} else {
			logging.Error("FRONTEND", "Error during backend shutdown:", err.Error())
		}
	}
	_ = rpcClient.Close()
}

// startFrontendServer starts the frontend RPC server.
func startFrontendServer() {
	common.ShouldNotError(rpc.Register(&RPCFrontendPacket{}))
	address := config.FrontendAddress

	l, err := net.Listen("tcp", address)
	if err != nil {
		logging.Error("FRONTEND", "Failed to listen on", aurora.BrightCyan(address))
		panic(err)
	}

	logging.Notice("FRONTEND", "Listening on", aurora.BrightCyan(address))

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				logging.Error("FRONTEND", "Failed to accept connection on", aurora.BrightCyan(address))
				time.Sleep(acceptErrorBackoff)
				continue
			}

			go rpc.ServeConn(conn)
		}
	}()
}

// backendStopping belongs to the backend process started last: true once the frontend stops or reloads it on purpose.
// Each process has its own, because at a reload the old one can still be ending when the new one has started.
var backendStopping atomic.Pointer[atomic.Bool]

func stopBackendOnPurpose() {
	if s := backendStopping.Load(); s != nil {
		s.Store(true)
	}
}

// backendExit handles the end of a backend process: unless it was stopped on purpose, the frontend ends too, so that
// the service manager starts both again (nobody can log in without a backend).
func backendExit(stopping *atomic.Bool, err error, exit func(int)) {
	if stopping.Load() {
		return
	}
	logging.Error("FRONTEND", "The backend ended by itself:", err, "- stopping so that both start again")
	exit(1)
}

// startBackendProcess starts the backend process and (optionally) waits for the RPC server to start.
// If wait is true, expects the RPC mutex to be locked.
func startBackendProcess(reload bool, wait bool) {
	exe, err := os.Executable()
	if err != nil {
		logging.Error("FRONTEND", "Failed to get executable path")
		panic(err)
	}

	logging.Info("FRONTEND", "Running from", aurora.BrightCyan(exe))

	var cmd *exec.Cmd
	if reload {
		cmd = exec.Command(exe, "backend", "--nosignal")
	} else {
		cmd = exec.Command(exe, "backend", "--noreload", "--nosignal")
	}

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err = cmd.Start()
	if err != nil {
		logging.Error("FRONTEND", "Failed to start backend process")
		panic(err)
	}
	stopping := new(atomic.Bool)
	backendStopping.Store(stopping)
	go func() { backendExit(stopping, cmd.Wait(), os.Exit) }()

	if wait {
		waitForBackend()
	}
}

// waitForBackend waits for the backend to start.
// Expects the RPC mutex to be locked.
func waitForBackend() {
	rpcWaiting.Store(true)
	<-backendReady
	backendReady = make(chan struct{})

	for {
		client, err := rpc.Dial("tcp", config.FrontendBackendAddress)
		if err == nil {
			rpcClient = client
			rpcMutex.Unlock()

			rpcWaiting.Store(false)
			logging.Notice("FRONTEND", "Connected to backend")

			return
		}

		<-time.After(50 * time.Millisecond)
	}
}

// frontendListen listens on the specified port and forwards each packet to the backend
func frontendListen(server serverInfo) {
	address := *config.GameSpyAddress + ":" + strconv.Itoa(server.port)
	l, err := net.Listen(server.protocol, address)
	if err != nil {
		logging.Error("FRONTEND", "Failed to listen on", aurora.BrightCyan(address))
		return
	}

	logging.Notice("FRONTEND", "Listening on", aurora.BrightCyan(address), "for", aurora.BrightCyan(server.rpcName))

	// Increment by 1 for each connection, never decrement. Unlikely to overflow but it doesn't matter if it does.
	count := uint64(0)

	for {
		conn, err := l.Accept()
		if err != nil {
			logging.Error("FRONTEND", "Failed to accept connection on", aurora.BrightCyan(address))
			time.Sleep(acceptErrorBackoff)
			continue
		}

		// "tcp4" (and, if any future server used it, "tcp6") still produce a *net.TCPConn, same as "tcp" - only
		// the strict "tcp"-equality check needed updating when the servers list above moved to "tcp4".
		if strings.HasPrefix(server.protocol, "tcp") {
			err := conn.(*net.TCPConn).SetKeepAlive(true)
			if err != nil {
				logging.Warn("FRONTEND", "Unable to set keepalive", err.Error())
			}
		}

		count++

		go handleConnection(server, conn, count)
	}
}

// closeReason says in words how a read on a game connection ended (batch 147).
func closeReason(err error) string {
	switch {
	case errors.Is(err, io.EOF):
		return "closed by the console"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "silent for too long"
	case errors.Is(err, syscall.ETIMEDOUT):
		return "lost (no answer to TCP)"
	case errors.Is(err, net.ErrClosed):
		return "closed by the server"
	}
	return "ended: " + err.Error()
}

// logGPCMLoginRTT logs the kernel's smoothed TCP round-trip time once per GPCM login (the client's \login\
// packet), so connect-time reports can be split into network time and server time. It reports whether it
// logged. The address matches the backend's "GPCM:<addr>" login lines. bucket (batch 37) is the RTT as rttBucket
// for the backend's logged_in event ("" when unknown).
func logGPCMLoginRTT(conn net.Conn, data []byte) (logged bool, bucket string) {
	if !bytes.HasPrefix(data, []byte(`\login\`)) {
		return false, ""
	}
	srtt, rttvar, ok := tcpRTT(conn)
	if !ok {
		return true, ""
	}
	logging.Info("FRONTEND", "GPCM login", aurora.Cyan(conn.RemoteAddr().String()), "TCP srtt", aurora.BrightCyan(srtt.Round(time.Microsecond)), "rttvar", aurora.BrightCyan(rttvar.Round(time.Microsecond)))
	return true, rttBucket(srtt)
}

// rttBucket: the login round-trip time in the dashboard's buckets (batch 37, data review: bucketed, never raw).
func rttBucket(d time.Duration) string {
	switch {
	case d < 50*time.Millisecond:
		return "<50"
	case d < 100*time.Millisecond:
		return "50-100"
	case d < 200*time.Millisecond:
		return "100-200"
	default:
		return "200+"
	}
}

// handleConnection forwards packets between the frontend and backend
func handleConnection(server serverInfo, conn net.Conn, index uint64) {
	defer func() {
		_ = conn.Close()
	}()

	// Code audit of release 2dcfbc3, tier 1 item 4: per-(server, IP) connection cap, checked before this
	// connection is forwarded to the backend at all.
	ip := strings.Split(conn.RemoteAddr().String(), ":")[0]
	if !connlimit.Acquire(server.rpcName, ip) {
		if connlimit.Full(server.rpcName) {
			if ffclimit.Allow(ffclimit.RefusedConnLog, "total "+server.rpcName) {
				logging.Warn("FRONTEND", "The total connection limit of", aurora.Cyan(server.rpcName), "is reached - refusing new connections")
			}
		} else if ffclimit.Allow(ffclimit.RefusedConnLog, ip) {
			logging.Warn("FRONTEND", "Too many connections from", aurora.Cyan(ip), "to", aurora.Cyan(server.rpcName), "- refusing")
		}
		return
	}
	defer connlimit.Release(server.rpcName, ip)

	raw := conn
	conn = sendqueue.New(raw, sendPacketWriteTimeout, func(err error) {
		logging.Warn("FRONTEND", "Closing", server.rpcName, "connection", index, "after a failed write:", err)
	})

	rpcMutex.Lock()
	rpcBusyCount.Add(1)
	pConn := &conn
	connMutex.Lock()
	connections[server.rpcName][index] = pConn
	connMutex.Unlock()
	rpcMutex.Unlock()

	err := rpcClient.Call("RPCPacket.NewConnection", RPCPacket{Server: server.rpcName, Index: index, Address: conn.RemoteAddr().String(), Data: []byte{}}, nil)

	rpcBusyCount.Done()

	if err != nil {
		logging.Error("FRONTEND", "Failed to forward new connection to backend:", err)

		rpcMutex.Lock()
		connMutex.Lock()
		delete(connections[server.rpcName], index)
		connMutex.Unlock()
		rpcMutex.Unlock()
		return
	}

	// Code audit of release 2dcfbc3, tier 1 item 4: a connection that never sends anything, or goes silent
	// mid-session, must not tie up a goroutine and a file descriptor forever - conn.Read below has no deadline
	// otherwise. Short before the first byte ever arrives (any real client starts talking almost immediately);
	// refreshed to the longer steady-state timeout on every read after that.
	firstRead := true
	rttLogged := false
	lastData := time.Now()

	for {
		if firstRead {
			_ = conn.SetReadDeadline(time.Now().Add(gameConnPreLoginReadTimeout))
		} else {
			_ = conn.SetReadDeadline(time.Now().Add(gameConnReadTimeout))
		}

		buffer := make([]byte, 1024)
		n, err := conn.Read(buffer)
		if err != nil {
			if server.rpcName == "gpcm" && !firstRead {
				logging.Info("FRONTEND", "GPCM connection", conn.RemoteAddr().String(), closeReason(err)+",",
					time.Since(lastData).Round(100*time.Millisecond).String(), "after its last data")
			}
			break
		}
		firstRead = false
		lastData = time.Now()

		if n == 0 {
			continue
		}

		bucket := ""
		if server.rpcName == "gpcm" && !rttLogged {
			rttLogged, bucket = logGPCMLoginRTT(raw, buffer[:n])
		}

		rpcMutex.Lock()
		rpcBusyCount.Add(1)
		rpcMutex.Unlock()

		// Forward the packet to the backend
		err = rpcClient.Call("RPCPacket.HandlePacket", RPCPacket{Server: server.rpcName, Index: index, Address: conn.RemoteAddr().String(), Data: buffer[:n], RTTBucket: bucket}, nil)

		rpcBusyCount.Done()

		if err != nil {
			logging.Error("FRONTEND", "Failed to forward packet to backend:", err)
			if err == rpc.ErrShutdown {
				os.Exit(1)
			}
			break
		}
	}

	rpcMutex.Lock()
	connMutex.Lock()
	if connections[server.rpcName][index] != pConn {
		connMutex.Unlock()
		rpcMutex.Unlock()
		return
	}
	delete(connections[server.rpcName], index)
	connMutex.Unlock()

	rpcBusyCount.Add(1)
	rpcMutex.Unlock()

	err = rpcClient.Call("RPCPacket.CloseConnection", RPCPacket{Server: server.rpcName, Index: index, Address: conn.RemoteAddr().String(), Data: []byte{}}, nil)

	rpcBusyCount.Done()

	if err != nil {
		logging.Error("FRONTEND", "Failed to forward close connection to backend:", err)
		if err == rpc.ErrShutdown {
			os.Exit(1)
		}
	}
}

var (
	ErrBadIndex = errors.New("incorrect connection index")
	ErrorBusy   = errors.New("backend is busy")
)

// A client that stops reading may hold up its own packets for this long, then its connection is closed.
const sendPacketWriteTimeout = 5 * time.Second

func (r *RPCFrontendPacket) SendPacket(args RPCFrontendPacket, _ *struct{}) error {
	defer recoverRPCMethod("RPCFrontendPacket.SendPacket")

	// connMutex, not rpcMutex: see connMutex. Batch 137: the packet goes into the connection's own queue, so the backend
	// never waits for a client (it often holds a lock while it sends). A failed write closes the connection: a partial or
	// skipped packet would leave the client's GameSpy stream out of sync. handleConnection's Read then fails and runs its
	// normal disconnect path (backend CloseConnection).
	connMutex.Lock()
	conn := connections[args.Server][args.Index]
	connMutex.Unlock()
	if conn == nil {
		return ErrBadIndex
	}
	return (*conn).(*sendqueue.Conn).Send(args.Data)
}

// RPCFrontendPacket.CloseConnection is called by the backend to close a connection
func (r *RPCFrontendPacket) CloseConnection(args RPCFrontendPacket, _ *struct{}) error {
	connMutex.Lock()
	defer connMutex.Unlock()

	conn := connections[args.Server][args.Index]
	if conn == nil {
		return ErrBadIndex
	}

	return (*conn).Close()
}

// RPCFrontendPacket.ReloadBackend is called by an external program to reload the backend
func (r *RPCFrontendPacket) ReloadBackend(_ struct{}, _ *struct{}) error {
	var stateUid string
	common.ShouldNotError(r.ShutdownBackend(struct{}{}, &stateUid))

	err := rpcClient.Call("RPCPacket.Shutdown", stateUid, nil)
	if err != nil && !strings.Contains(err.Error(), "An existing connection was forcibly closed by the remote host.") {
		logging.Error("FRONTEND", "Failed to reload backend:", err)
	}

	err = rpcClient.Close()
	if err != nil {
		logging.Error("FRONTEND", "Failed to close RPC client:", err)
	}

	// Unlocks the mutex locked by ShutdownBackend
	startBackendProcess(true, true)

	return nil
}

// RPCFrontendPacket.ShutdownBackend is called by the backend to prepare for shutdown
func (r *RPCFrontendPacket) ShutdownBackend(_ struct{}, uuid *string) error {
	stopBackendOnPurpose()
	logging.Notice("FRONTEND", "Shutting down backend")

	// Ops review S2: held server-browser answers (up to hold_empty_ms) and held RESERVATIONs would otherwise keep
	// rpcBusyCount up to their caps while rpcMutex freezes every player's traffic.
	releaseBackendHolds(rpcClient)

	// Lock indefinitely
	rpcMutex.Lock()

	rpcBusyCount.Wait()

	if !integrated {
		go waitForBackend()

		frontendUuid = common.RandomString(32)
		*uuid = frontendUuid
	} else {
		*uuid = ""
	}

	return nil
}

// RPCFrontendPacket.VerifyState is called by the backend to verify the state UUID
func (r *RPCFrontendPacket) VerifyState(uuid string, reload *bool) error {
	if rpcMutex.TryLock() {
		rpcMutex.Unlock()
		logging.Error("FRONTEND", "Failed to verify UUID, backend is active")
		*reload = false
		return ErrorBusy
	}

	if uuid != frontendUuid {
		logging.Notice("FRONTEND", "VerifyState: Resetting all connections")

		// Close all connections
		connMutex.Lock()
		defer connMutex.Unlock()
		for _, server := range connections {
			for index, conn := range server {
				_ = (*conn).Close()
				delete(server, index)
			}
		}

		*reload = false
		return nil
	}

	*reload = uuid != ""

	return nil
}

// RPCFrontendPacket.Ready is called by the backend to indicate it is ready to accept connections
func (r *RPCFrontendPacket) Ready(_ struct{}, _ *struct{}) error {
	close(backendReady)

	return nil
}

// backendGoneOnShutdown: the backend quits while answering RPCPacket.Shutdown, so the call ends with EOF /
// closed connection / rpc.ErrShutdown on every normal restart.
func backendGoneOnShutdown(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, rpc.ErrShutdown) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
