package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	address := flag.String("listen", "127.0.0.1:34410", "adresa a port webové aplikace")
	dir := flag.String("data", "data", "adresář nastavení a záloh")
	pidFile := flag.String("pid-file", "", "soubor s PID běžící služby")
	ffmpeg := flag.String("ffmpeg", "", "cesta k FFmpeg pro zmenšení a kompatibilní přehrávání")
	tlsCert := flag.String("tls-cert", "", "soubor certifikátu HTTPS (PEM)")
	tlsKey := flag.String("tls-key", "", "soukromý klíč HTTPS (PEM)")
	recovery := flag.Bool("generate-recovery-code", false, "vygenerovat obnovovací kód (pouze při zastavené službě)")
	flag.Parse()
	if *recovery {
		if err := printOfflineRecovery(*dir); err != nil {
			log.Fatal(err)
		}
		return
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("HTTPS vyžaduje certifikát i klíč")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a, err := openApp(ctx, *dir)
	if err != nil {
		log.Fatal(err)
	}
	a.configureFFmpeg(*ffmpeg)
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		log.Fatal(err)
	}
	if *pidFile != "" {
		if err := os.WriteFile(*pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
			log.Fatal(err)
		}
		defer os.Remove(*pidFile)
	}
	server := &http.Server{
		Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 2 * time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go a.schedule()
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 7*time.Second)
		defer stop()
		server.Shutdown(shutdown)
		close(stopped)
	}()
	log.Printf("LadímTV naslouchá na %s", listener.Addr())
	if *tlsCert != "" {
		err = server.ServeTLS(listener, *tlsCert, *tlsKey)
	} else {
		err = server.Serve(listener)
	}
	if !errors.Is(err, http.ErrServerClosed) {
		log.Printf("webová služba: %v", err)
		return
	}
	<-stopped
}

func (a *app) schedule() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for a.ctx.Err() == nil {
		s := a.snapshot()
		if source, due := scheduledSource(s, time.Now()); due {
			if source == "" {
				a.scheduledRefresh("playlist")
				a.scheduledRefresh("guides")
			} else {
				a.scheduledRefresh(source)
			}
		}
		if seznamDue(a.snapshot(), time.Now()) {
			a.scheduledRefresh(seznamSourceID)
		}
		a.pruneJournals(time.Now())
		if err := a.dailyBackup(); err != nil {
			log.Printf("automatická záloha: %v", err)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *app) scheduledRefresh(source string) {
	if err := a.refreshSourceTriggered(source, "Automatická"); err != nil && !errors.Is(err, errRefreshRunning) && a.ctx.Err() == nil {
		log.Printf("automatická aktualizace %s: %v", source, err)
	}
}

func scheduledSource(s state, now time.Time) (string, bool) {
	playlist := s.Settings.PlaylistURL != "" && s.Settings.PlaylistCalendar.due(s.LastAttempt, now, s.Settings.RefreshHours)
	interval := s.Settings.guideInterval()
	guides := len(s.Settings.Guides) > 0 && s.Settings.GuideCalendar.due(s.LastGuideAttempt, now, interval)
	switch {
	case playlist && guides:
		return "", true
	case playlist:
		return "playlist", true
	case guides:
		return "guides", true
	default:
		return "", false
	}
}
