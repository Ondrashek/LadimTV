package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	streamIdle    = 15 * time.Second
	hlsIdle       = 18 * time.Second
	streamStartup = 6 * time.Second
	streamRelease = 2500 * time.Millisecond
)

type streamSource struct {
	address       string
	kind          string
	agent         string
	referer       string
	finalFallback bool
}

func playbackSource(ch channel) streamSource {
	source := streamSource{address: ch.URL, kind: streamKind(ch.URL)}
	for _, opt := range ch.Extra {
		name, value, _ := strings.Cut(opt, "=")
		switch strings.ToLower(name) {
		case "#extvlcopt:http-user-agent":
			source.agent = cleanLine(value)
		case "#extvlcopt:http-referrer", "#extvlcopt:http-referer":
			source.referer = cleanLine(value)
		}
	}
	return source
}

func streamKind(address string) string {
	u, err := httpURL(address)
	if err != nil {
		return ""
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".ts", ".mpegts":
		return "mpegts"
	case ".m3u8", ".m3u":
		return "hls"
	case ".flv":
		return "flv"
	default:
		return "native"
	}
}

type playbackManager struct {
	mu              sync.Mutex
	active          map[string]*playbackSession
	ended           map[string]time.Time
	client          *http.Client
	ffmpeg          string
	ffmpegReconnect []string
	journal         playbackLog
}

type playbackSession struct {
	id, owner, channel string
	sources            []streamSource
	expires            time.Time
	inflight           int
	root, hls, stopped bool
	stopRoot           context.CancelFunc
	rootContext        context.Context
	rootDone           chan struct{}
	done               chan struct{}
	ctx                context.Context
	cancel             context.CancelFunc
	info               playbackInfo
	current            int
	broken             bool
	lastAssetFailure   time.Time
	assets             map[string]hlsAsset
	// Only the single root request writes the sequence fields.
	sequenceEnd, sequenceOffset, discontinuityAt int64
}

func newPlaybackManager() playbackManager {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = streamStartup
	transport.MaxResponseHeaderBytes = 128 << 10
	return playbackManager{
		active: make(map[string]*playbackSession),
		ended:  make(map[string]time.Time),
		client: &http.Client{Transport: transport},
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

var webPlaybackID = regexp.MustCompile("^[a-zA-Z0-9_-]{12,64}$")

func playbackOwner(r *http.Request, web string) string {
	return clientIP(r) + "\x00" + r.UserAgent() + "\x00" + web
}

func (p *playbackManager) begin(ctx context.Context, owner, channel string, sources []streamSource, limit int, cancel context.CancelFunc, info playbackInfo) (*playbackSession, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	now := time.Now()
	for key, expires := range p.ended {
		if !expires.After(now) {
			delete(p.ended, key)
		}
	}
	if p.ended[owner].After(now) {
		return nil, 0, context.Canceled
	}
	for _, session := range p.active {
		if session.inflight == 0 && !session.expires.After(now) {
			p.stop(session)
		}
	}
	for _, session := range p.active {
		if session.owner != owner || !session.hls || session.stopped {
			continue
		}
		if session.channel == channel && session.info.Mode == info.Mode && session.info.Height == info.Height {
			if session.root {
				return nil, 0, errStreamLimit
			}
			session.root = true
			session.stopRoot = cancel
			session.rootContext = ctx
			session.rootDone = make(chan struct{})
			session.inflight++
			index := session.current
			if session.broken && index+1 < len(session.sources) {
				index++
			}
			return session, index, nil
		}
		p.stop(session)
	}
	if len(p.active) >= limit {
		return nil, 0, errStreamLimit
	}
	sessionContext, stop := context.WithCancel(context.Background())
	session := &playbackSession{
		id: randomSecret(), owner: owner, channel: channel, sources: sources,
		root: true, stopRoot: cancel, inflight: 1, discontinuityAt: -1,
		ctx: sessionContext, cancel: stop, info: info,
		rootContext: ctx, rootDone: make(chan struct{}), done: make(chan struct{}),
	}
	p.active[session.id] = session
	return session, 0, nil
}

var errStreamLimit = errors.New("limit souběžných přehrávání je vyčerpaný")

func (p *playbackManager) finish(session *playbackSession, root bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	session.inflight--
	if root {
		session.root = false
		session.stopRoot = nil
		session.rootContext = nil
		close(session.rootDone)
		session.rootDone = nil
	}
	if session.inflight == 0 && (session.stopped || !session.hls || !session.expires.After(time.Now())) {
		p.stop(session)
	}
}

// Let an outgoing request release its slot before retrying the reservation.
// VLC can reopen a stream before it closes the previous HTTP connection.
func (p *playbackManager) waitForSlot(ctx context.Context, owner string, vlc bool) {
	p.mu.Lock()
	var done <-chan struct{}
	for _, session := range p.active {
		if session.stopped {
			done = session.done
			break
		}
		if !session.root {
			continue
		}
		if vlc && session.owner == owner {
			if !session.hls {
				// Keep the reservation until the relay or FFmpeg has actually exited.
				p.stop(session)
			}
			done = session.rootDone
			break
		}
		if !session.hls && session.rootContext.Err() != nil {
			done = session.rootDone
			break
		}
	}
	p.mu.Unlock()
	if done == nil {
		return
	}
	timer := time.NewTimer(streamRelease)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-ctx.Done():
	}
}

func (p *playbackManager) limitDetails() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	holders := make([]string, 0, len(p.active))
	for _, session := range p.active {
		holders = append(holders, firstValue(session.info.Channel, "kanál")+" ("+session.info.Client+")")
	}
	if len(holders) == 0 {
		return errStreamLimit.Error()
	}
	return errStreamLimit.Error() + " · obsazeno: " + strings.Join(holders, ", ")
}

func (p *playbackManager) release(owner string) []<-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ended) < 4096 {
		p.ended[owner] = time.Now().Add(30 * time.Second)
	}
	var done []<-chan struct{}
	for _, session := range p.active {
		if session.owner == owner {
			p.stop(session)
			done = append(done, session.done)
		}
	}
	return done
}

// The caller holds p.mu. Existing requests retain their slot until they return.
func (p *playbackManager) stop(session *playbackSession) {
	if !session.stopped {
		session.stopped = true
		session.expires = time.Time{}
		session.cancel()
		if session.stopRoot != nil {
			session.stopRoot()
		}
	}
	if session.inflight == 0 {
		delete(p.active, session.id)
		close(session.done)
	}
}

type upstreamStream struct {
	response *http.Response
	reader   *bufio.Reader
	cancel   context.CancelFunc
}

func (s upstreamStream) close() {
	s.cancel()
	s.response.Body.Close()
}

// Cancel an upstream request whose body stops delivering data.
type streamReader struct {
	reader io.Reader
	cancel context.CancelFunc
	idle   time.Duration
}

func (r streamReader) Read(p []byte) (int, error) {
	idle := r.idle
	if idle <= 0 {
		idle = streamIdle
	}
	timer := time.AfterFunc(idle, r.cancel)
	defer timer.Stop()
	return r.reader.Read(p)
}

func (p *playbackManager) open(ctx context.Context, source streamSource, address, acceptRange, userAgent string) (upstreamStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		cancel()
		return upstreamStream{}, err
	}
	req.Header.Set("User-Agent", firstValue(source.agent, userAgent, "LadimTV"))
	if source.referer != "" {
		req.Header.Set("Referer", source.referer)
	}
	if acceptRange != "" {
		req.Header.Set("Range", acceptRange)
	}
	timer := time.AfterFunc(streamIdle, cancel)
	defer timer.Stop()
	response, err := p.client.Do(req)
	if err != nil {
		cancel()
		return upstreamStream{}, err
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		cancel()
		response.Body.Close()
		return upstreamStream{}, fmt.Errorf("zdroj odpověděl HTTP %d", response.StatusCode)
	}
	return upstreamStream{response, bufio.NewReader(streamReader{reader: response.Body, cancel: cancel}), cancel}, nil
}

func (a *app) stream(w http.ResponseWriter, r *http.Request) {
	a.serveStream(w, r, false)
}

func (a *app) previewStream(w http.ResponseWriter, r *http.Request) {
	a.serveStream(w, r, true)
}

func (a *app) serveStream(w http.ResponseWriter, r *http.Request, preview bool) {
	w.Header().Set("Content-Security-Policy", "sandbox")
	s := a.snapshot()
	web := r.URL.Query().Get("web")
	if preview {
		if !webPlaybackID.MatchString(web) || !a.authorized(r) {
			http.Error(w, "Přihlaste se do správy", http.StatusForbidden)
			return
		}
	} else if web != "" {
		if !webPlaybackID.MatchString(web) || !a.canWatch(r) {
			http.Error(w, "Přihlaste se k přehrávání", http.StatusForbidden)
			return
		}
	} else if !a.allowPlayer(w, r, s) {
		return
	}
	id, _, _ := strings.Cut(r.PathValue("id"), ".")
	var source streamSource
	available := map[string]streamSource{}
	edit := s.Edits[id]
	info := playbackInfo{Client: "Externí přehrávač", Mode: modeRelay}
	if preview {
		info.Client = "Náhled"
	} else if web != "" {
		info.Client = "Web"
	}
	if preview || !edit.Hidden {
		for _, ch := range s.Channels {
			available[ch.ID] = playbackSource(ch)
			if ch.ID == id {
				source = available[id]
				info.Channel = firstValue(edit.Name, ch.Name)
			}
		}
	}
	if source.kind == "" {
		if r.Method == http.MethodGet {
			a.play.record(info, "error", "Kanál nemá dostupný stream přes HTTP.")
		}
		http.Error(w, "Kanál nemá dostupný stream přes HTTP", http.StatusNotFound)
		return
	}
	compat := web != "" && r.URL.Query().Get("compat") == "1"
	height := edit.quality(s.Settings.StreamHeight)
	if !compat && web != "" {
		height = 0
	}
	if compat && height == 0 {
		height = 720
	}
	transcode := a.play.ffmpeg != "" && height != 0
	info.Height = height
	info.Encoder = s.Settings.FFmpegEncoder
	info.Device = s.Settings.FFmpegDevice
	info.LowLatency = s.Settings.FFmpegLowLatency
	if transcode {
		info.Mode = modeFFmpeg
	}
	if compat && !transcode {
		a.play.record(info, "error", "Kompatibilní režim vyžaduje FFmpeg.")
		http.Error(w, "Kompatibilní režim vyžaduje FFmpeg", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodHead {
		kind := source.kind
		if transcode {
			kind = "mpegts"
		}
		setMediaType(w, kind, "")
		return
	}
	sources := []streamSource{source}
	seen := map[string]bool{source.address: true}
	for _, bid := range edit.backupIDs() {
		b := available[bid]
		if b.kind != "" && !seen[b.address] {
			sources = append(sources, b)
			seen[b.address] = true
		}
	}
	// Last retry of the original playlist address, with original request headers.
	if len(sources) > 1 && edit.Backups != "" {
		source.finalFallback = true
		sources = append(sources, source)
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopRequest := func() {
		cancel()
		http.NewResponseController(w).SetWriteDeadline(time.Now())
	}
	owner := playbackOwner(r, web)
	session, index, err := a.play.begin(ctx, owner, id, sources, s.Settings.StreamLimit, stopRequest, info)
	if errors.Is(err, errStreamLimit) {
		vlc := web == "" && strings.HasPrefix(strings.ToLower(r.UserAgent()), "vlc/")
		a.play.waitForSlot(ctx, owner, vlc)
		session, index, err = a.play.begin(ctx, owner, id, sources, s.Settings.StreamLimit, stopRequest, info)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			http.Error(w, "Přehrávání bylo ukončeno", http.StatusGone)
			return
		}
		a.play.record(info, "error", a.play.limitDetails())
		w.Header().Set("Retry-After", "2")
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	defer a.play.finish(session, true)
	if transcode {
		a.play.serveTranscoded(w, r.WithContext(ctx), session)
		return
	}
	a.play.serve(w, r.WithContext(ctx), session, index)
}

func (p *playbackManager) serve(w http.ResponseWriter, r *http.Request, s *playbackSession, start int) {
	rawStarted, hls := false, s.hls
	for index := start; index < len(s.sources) && r.Context().Err() == nil; index++ {
		source := s.sources[index]
		if source.finalFallback && !rawStarted && !hls && s.info.Client == "Externí přehrávač" {
			p.redirectOriginal(w, r, s.info, source)
			return
		}
		upstream, prefix, err := p.openStream(r, source)
		if err != nil {
			if r.Context().Err() == nil {
				p.record(s.info, "error", "Nelze načíst stream · "+sourceLabel(index)+": "+upstreamReason(err))
			}
			continue
		}
		contentType := upstream.response.Header.Get("Content-Type")
		switch {
		case strings.HasPrefix(strings.TrimPrefix(string(prefix), "\ufeff"), "#EXTM3U"):
			if !rawStarted {
				logStart := !s.hls || index != s.current
				err := p.serveManifest(w, r, s, index, upstream)
				upstream.close()
				if err == nil {
					if logStart {
						p.record(s.info, "info", "Načten manifest HLS · "+sourceLabel(index))
					}
					return
				}
				if r.Context().Err() == nil {
					p.record(s.info, "error", "Chyba manifestu HLS · "+sourceLabel(index)+": "+upstreamReason(err))
				}
				continue
			}
		case !hls && len(prefix) > 0 && !strings.HasPrefix(contentType, "text/") && !strings.HasPrefix(contentType, "application/json"):
			kind := source.kind
			if strings.Contains(contentType, "mp2t") {
				kind = "mpegts"
			}
			if kind == "native" && len(prefix) >= 4 && prefix[0] == 0x47 && prefix[3]&0x30 != 0 {
				kind = "mpegts"
			}
			if strings.HasPrefix(string(prefix), "FLV\x01") {
				kind = "flv"
			}
			if rawStarted && kind != "mpegts" {
				upstream.close()
				p.record(s.info, "error", "Záložní zdroj nemá stejný formát MPEG-TS.")
				continue
			}
			p.record(s.info, "info", "Stream spuštěn · "+sourceLabel(index))
			if !rawStarted {
				setMediaType(w, kind, contentType)
				if kind != "mpegts" || upstream.response.StatusCode == http.StatusPartialContent {
					copyMediaHeaders(w, upstream.response)
					w.WriteHeader(upstream.response.StatusCode)
					disconnected, err := copyLive(w, upstream.reader)
					upstream.close()
					if !disconnected && err != nil && !errors.Is(err, io.EOF) && r.Context().Err() == nil {
						p.record(s.info, "error", "Stream se přerušil: "+upstreamReason(err))
					}
					return
				}
				rawStarted = true
			}
			disconnected, err := copyLive(w, upstream.reader)
			upstream.close()
			if disconnected {
				return
			}
			if r.Context().Err() == nil && err != nil {
				reason := "zdroj ukončil živý stream"
				if !errors.Is(err, io.EOF) {
					reason = upstreamReason(err)
				}
				p.record(s.info, "error", "Živý stream se přerušil · "+sourceLabel(index)+": "+reason)
			}
			continue
		}
		upstream.close()
		if r.Context().Err() == nil {
			p.record(s.info, "error", "Zdroj neposlal média v použitelném formátu · "+sourceLabel(index))
		}
	}
	if !rawStarted && r.Context().Err() == nil {
		http.Error(w, "Stream není dostupný", http.StatusBadGateway)
	}
}

func (p *playbackManager) openStream(r *http.Request, source streamSource) (upstreamStream, []byte, error) {
	ctx, cancel := context.WithCancel(r.Context())
	timer := time.AfterFunc(streamStartup, cancel)
	defer timer.Stop()
	upstream, err := p.open(ctx, source, source.address, r.Header.Get("Range"), r.UserAgent())
	if err != nil {
		cancel()
		return upstreamStream{}, nil, err
	}
	stop := upstream.cancel
	upstream.cancel = func() { stop(); cancel() }
	prefix, err := upstream.reader.Peek(10)
	if len(prefix) == 0 && err != nil {
		upstream.close()
		if errors.Is(err, io.EOF) {
			err = errors.New("zdroj odeslal prázdnou odpověď")
		}
		return upstreamStream{}, nil, err
	}
	return upstream, prefix, nil
}

func setMediaType(w http.ResponseWriter, kind, upstream string) {
	switch kind {
	case "mpegts":
		w.Header().Set("Content-Type", "video/mp2t")
	case "hls":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	case "flv":
		w.Header().Set("Content-Type", "video/x-flv")
	default:
		w.Header().Set("Content-Type", firstValue(upstream, "application/octet-stream"))
	}
}

func copyMediaHeaders(w http.ResponseWriter, response *http.Response) {
	for _, key := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if value := response.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
}

// Return true only when the downstream player has disconnected or stopped reading.
func copyLive(w http.ResponseWriter, upstream io.Reader) (bool, error) {
	control := http.NewResponseController(w)
	buffer := make([]byte, 32<<10)
	for {
		n, err := upstream.Read(buffer)
		if n > 0 {
			control.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return true, writeErr
			}
			if flushErr := control.Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
				return true, flushErr
			}
		}
		if err != nil {
			control.SetWriteDeadline(time.Time{})
			return false, err
		}
	}
}

func (a *app) stopPlayback(w http.ResponseWriter, r *http.Request) {
	web := r.PathValue("web")
	if webPlaybackID.MatchString(web) {
		ctx, cancel := context.WithTimeout(r.Context(), streamRelease)
		defer cancel()
		for _, done := range a.play.release(playbackOwner(r, web)) {
			select {
			case <-done:
			case <-ctx.Done():
				problem(w, http.StatusServiceUnavailable, "přehrávání se ještě ukončuje")
				return
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// A redirect is only possible before media headers/body have been committed.
func (p *playbackManager) redirectOriginal(w http.ResponseWriter, r *http.Request, info playbackInfo, source streamSource) {
	p.record(info, "warning", "Zálohy nedostupné · přesměrování klienta na původní URL playlistu.")
	w.Header().Del("Content-Type")
	http.Redirect(w, r, source.address, http.StatusTemporaryRedirect)
}
