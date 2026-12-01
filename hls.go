package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type hlsAsset struct {
	address  string
	touched  time.Time
	source   int
	playlist bool
}

var hlsURI = regexp.MustCompile("[,:]URI=\"([^\"\r\n]+)\"")
var hlsExtension = regexp.MustCompile("^[.][a-zA-Z0-9]{1,8}$")

func readManifest(upstream upstreamStream) ([]string, error) {
	const maxManifest = 2 << 20
	data, err := io.ReadAll(io.LimitReader(upstream.reader, maxManifest+1))
	if err != nil || len(data) > maxManifest {
		return nil, errors.New("neúplný HLS playlist")
	}
	value := strings.TrimPrefix(string(data), "\ufeff")
	if !strings.HasPrefix(value, "#EXTM3U") {
		return nil, errors.New("neplatný HLS playlist")
	}
	return strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n"), nil
}

var hlsAttribute = regexp.MustCompile(`(?:^|,)([A-Z0-9-]+)=("[^"]*"|[^,]*)`)

func hlsAttributes(line string) map[string]string {
	_, value, _ := strings.Cut(line, ":")
	attrs := make(map[string]string)
	for _, match := range hlsAttribute.FindAllStringSubmatch(value, -1) {
		attrs[match[1]] = strings.Trim(match[2], `"`)
	}
	return attrs
}

type hlsVariant struct {
	line, uri         string
	height, bandwidth int
}

func selectVariant(lines []string, limit int) hlsVariant {
	var first, best, smallest hlsVariant
	for i, line := range lines {
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			for _, next := range lines[i+1:] {
				next = strings.TrimSpace(next)
				if strings.HasPrefix(next, "#EXT-X-STREAM-INF:") {
					break
				}
				if next == "" || strings.HasPrefix(next, "#") {
					continue
				}
				attrs := hlsAttributes(line)
				_, value, _ := strings.Cut(attrs["RESOLUTION"], "x")
				height, _ := strconv.Atoi(value)
				bw, _ := strconv.Atoi(attrs["BANDWIDTH"])
				variant := hlsVariant{line, next, height, bw}
				if limit <= 0 {
					return variant
				}
				if first.uri == "" {
					first = variant
				}
				// Prefer a declared resolution closest to the limit. If every
				// declared variant exceeds it, use the smallest known variant.
				if height > 0 {
					if smallest.uri == "" || height < smallest.height || (height == smallest.height && bw < smallest.bandwidth) {
						smallest = variant
					}
					if height <= limit && (height > best.height || (height == best.height && bw < best.bandwidth)) {
						best = variant
					}
				} else if first.height == 0 && bw > 0 && (first.bandwidth == 0 || bw < first.bandwidth) {
					first = variant
				}
				break
			}
		}
	}
	if best.uri != "" {
		return best
	}
	if smallest.uri != "" {
		return smallest
	}
	return first
}

func variantMaster(lines []string, variant hlsVariant) []string {
	attrs := hlsAttributes(variant.line)
	master := []string{"#EXTM3U"}
	var renditions []string
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			media := hlsAttributes(line)
			if group := media["GROUP-ID"]; group != "" && group == attrs[media["TYPE"]] {
				renditions = append(renditions, line)
			}
		case strings.HasPrefix(line, "#EXT-X-VERSION:"), strings.HasPrefix(line, "#EXT-X-SESSION-KEY:"), line == "#EXT-X-INDEPENDENT-SEGMENTS":
			master = append(master, line)
		}
	}
	if len(renditions) == 0 {
		return nil
	}
	return append(append(master, renditions...), variant.line, variant.uri)
}

func (p *playbackManager) serveManifest(w http.ResponseWriter, r *http.Request, session *playbackSession, index int, upstream upstreamStream) error {
	lines, err := readManifest(upstream)
	base := upstream.response.Request.URL
	master := false
	for depth := 0; err == nil; depth++ {
		choice := selectVariant(lines, session.info.Height)
		if choice.uri == "" {
			break
		}
		if selected := variantMaster(lines, choice); selected != nil {
			lines, master = selected, true
			break
		}
		address := resolveURL(base, choice.uri)
		if _, err := httpURL(address); err != nil || depth == 3 {
			return errors.New("neplatná stopa v HLS playlistu")
		}
		variant, err := p.open(r.Context(), session.sources[index], address, "", r.UserAgent())
		if err != nil {
			return err
		}
		lines, err = readManifest(variant)
		base = variant.response.Request.URL
		variant.close()
		if err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	manifest, assets, lifetime, err := rewriteManifest(session, index, lines, base, master)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if session.stopped {
		p.mu.Unlock()
		return context.Canceled
	}
	if session.current != index || session.assets == nil {
		session.assets = make(map[string]hlsAsset)
		session.broken = false
		session.lastAssetFailure = time.Time{}
	}
	registerAssets(session, assets, lifetime)
	session.hls, session.current = true, index
	p.mu.Unlock()
	setMediaType(w, "hls", "")
	io.WriteString(w, manifest)
	return nil
}

func registerAssets(session *playbackSession, assets map[string]hlsAsset, lifetime time.Duration) {
	deadline := time.Now().Add(-time.Minute)
	for key, asset := range session.assets {
		if asset.touched.Before(deadline) || len(session.assets) > 4096 {
			delete(session.assets, key)
		}
	}
	for key, asset := range assets {
		session.assets[key] = asset
	}
	session.expires = maxTime(session.expires, time.Now().Add(lifetime))
}

func rewriteManifest(s *playbackSession, index int, lines []string, base *url.URL, master bool) (string, map[string]hlsAsset, time.Duration, error) {
	assets := make(map[string]hlsAsset)
	now := time.Now()
	segmentCount, sequence := int64(0), int64(0)
	lifetime := hlsIdle
	sequenceLine := -1
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			sequenceLine = i
			sequence, _ = strconv.ParseInt(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 64)
		case strings.HasPrefix(line, "#EXT-X-TARGETDURATION:"):
			if seconds, err := strconv.Atoi(strings.TrimPrefix(line, "#EXT-X-TARGETDURATION:")); err == nil && seconds > 0 {
				lifetime = max(hlsIdle, time.Duration(min(seconds, 15)*3)*time.Second)
			}
		case strings.HasPrefix(line, "#EXTINF:"):
			segmentCount++
		}
	}
	if !master && segmentCount == 0 {
		return "", nil, 0, errors.New("HLS playlist nemá žádné segmenty")
	}
	offset, discontinuity := s.sequenceOffset, s.discontinuityAt
	if !master && s.hls && s.current != index {
		offset = max(s.sequenceEnd-sequence, 0)
		discontinuity = sequence + offset
	}
	local := func(value string, playlist bool) string {
		address := resolveURL(base, value)
		u, err := httpURL(address)
		if err != nil {
			return ""
		}
		ext := path.Ext(u.Path)
		if !hlsExtension.MatchString(ext) {
			ext = ""
		}
		if playlist {
			ext = ".m3u8"
		}
		key := hashID(strconv.Itoa(index)+"\x00"+address) + ext
		assets[key] = hlsAsset{address: address, touched: now, source: index, playlist: playlist}
		return "/media/" + s.id + "/" + key
	}
	var out strings.Builder
	for i, line := range lines {
		switch {
		case i == sequenceLine:
			line = "#EXT-X-MEDIA-SEQUENCE:" + strconv.FormatInt(sequence+offset, 10)
		case strings.HasPrefix(line, "#EXT-X-RENDITION-REPORT:"), strings.HasPrefix(line, "#EXT-X-SERVER-CONTROL:"), strings.HasPrefix(line, "#EXT-X-CONTENT-STEERING:"):
			continue
		case strings.HasPrefix(line, "#EXTINF:") && discontinuity == sequence+offset:
			if i == 0 || lines[i-1] != "#EXT-X-DISCONTINUITY" {
				out.WriteString("#EXT-X-DISCONTINUITY\n")
			}
			discontinuity = -1
		case strings.HasPrefix(line, "#"):
			valid := true
			line = hlsURI.ReplaceAllStringFunc(line, func(attr string) string {
				match := hlsURI.FindStringSubmatch(attr)
				address := local(match[1], master && strings.HasPrefix(line, "#EXT-X-MEDIA:"))
				if address == "" {
					valid = false
				}
				return attr[:1] + "URI=\"" + address + "\""
			})
			if !valid {
				return "", nil, 0, errors.New("nepodporovaná adresa v HLS")
			}
		case strings.TrimSpace(line) != "":
			line = local(strings.TrimSpace(line), master)
			if line == "" || len(assets) > 2048 {
				return "", nil, 0, errors.New("neplatný segment v HLS")
			}
		}
		out.WriteString(line)
		out.WriteByte('\n')
		if !master && i == 0 && sequenceLine < 0 && offset != 0 {
			out.WriteString("#EXT-X-MEDIA-SEQUENCE:" + strconv.FormatInt(sequence+offset, 10) + "\n")
		}
	}
	if !master {
		s.sequenceEnd = max(s.sequenceEnd, sequence+offset+segmentCount)
		if s.hls && s.current != index {
			s.discontinuityAt = sequence + offset
		}
		s.sequenceOffset = offset
	}
	return out.String(), assets, lifetime, nil
}

func (a *app) streamAsset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "sandbox")
	p := &a.play
	p.mu.Lock()
	session := p.active[r.PathValue("session")]
	if session == nil || !session.expires.After(time.Now()) {
		p.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	asset, ok := session.assets[r.PathValue("asset")]
	if !ok || asset.source != session.current || session.inflight >= 12 {
		p.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	session.inflight++
	asset.touched = time.Now()
	session.assets[r.PathValue("asset")] = asset
	session.expires = maxTime(session.expires, asset.touched.Add(hlsIdle))
	p.mu.Unlock()
	defer p.finish(session, false)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	woken := make(chan struct{})
	stop := context.AfterFunc(session.ctx, func() {
		defer close(woken)
		cancel()
		http.NewResponseController(w).SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-woken
		}
	}()
	upstream, err := p.open(ctx, session.sources[asset.source], asset.address, r.Header.Get("Range"), r.UserAgent())
	if err != nil {
		p.markAssetFailure(r, session, asset, err)
		http.Error(w, "Segment není dostupný", http.StatusBadGateway)
		return
	}
	defer upstream.close()
	if asset.playlist {
		if err := p.serveRendition(w, session, asset, upstream); err != nil {
			p.markAssetFailure(r, session, asset, err)
			http.Error(w, "Stopa není dostupná", http.StatusBadGateway)
		}
		return
	}
	contentType := upstream.response.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "video/") && !strings.HasPrefix(contentType, "audio/") {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	copyMediaHeaders(w, upstream.response)
	w.WriteHeader(upstream.response.StatusCode)
	if r.Method != http.MethodHead {
		disconnected, err := copyLive(w, upstream.reader)
		if !disconnected && err != nil && err != io.EOF {
			p.markAssetFailure(r, session, asset, err)
		}
	}
}

func (p *playbackManager) serveRendition(w http.ResponseWriter, session *playbackSession, asset hlsAsset, upstream upstreamStream) error {
	lines, err := readManifest(upstream)
	if err != nil {
		return err
	}
	master := false
	if variant := selectVariant(lines, 0); variant.uri != "" {
		master = true
		lines = variantMaster(lines, variant)
		if lines == nil {
			lines = []string{"#EXTM3U", variant.line, variant.uri}
		}
	}
	timeline := playbackSession{id: session.id, discontinuityAt: -1}
	manifest, assets, lifetime, err := rewriteManifest(&timeline, asset.source, lines, upstream.response.Request.URL, master)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if session.stopped || asset.source != session.current {
		p.mu.Unlock()
		return context.Canceled
	}
	registerAssets(session, assets, lifetime)
	p.mu.Unlock()
	setMediaType(w, "hls", "")
	_, err = io.WriteString(w, manifest)
	return err
}

func (p *playbackManager) markAssetFailure(r *http.Request, session *playbackSession, asset hlsAsset, err error) {
	if r.Context().Err() != nil || session.ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	logFailure := false
	if !session.stopped && asset.source == session.current {
		session.broken = true
		if time.Since(session.lastAssetFailure) >= 15*time.Second {
			session.lastAssetFailure = time.Now()
			logFailure = true
		}
	}
	p.mu.Unlock()
	if logFailure {
		p.record(session.info, "error", "Chyba segmentu nebo stopy HLS · "+sourceLabel(asset.source)+": "+upstreamReason(err))
	}
}

func maxTime(left, right time.Time) time.Time {
	if left.After(right) {
		return left
	}
	return right
}
