package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

func (p *playbackManager) serveTranscoded(w http.ResponseWriter, r *http.Request, session *playbackSession) {
	started := false
	info := session.info
	if info.Encoder == "" {
		info.Encoder = "software"
	}
	if hardwareEncoder(info.Encoder) {
		device, err := chooseRenderDevice(info.Device)
		if err != nil {
			p.record(info, "warning", "Hardwarové zařízení není dostupné, zkouším software · "+err.Error())
			info.Encoder = "software"
		} else {
			info.Device = device
		}
	}
	setMediaType(w, "mpegts", "")
	for index, source := range session.sources {
		if r.Context().Err() != nil {
			return
		}
		label := transcodeSourceLabel(source, index)
		if index > 0 {
			p.record(info, "warning", "Přepínám zdroj · "+label)
		}
		// Each source gets its configured hardware encoder first. Software
		// fallback is scoped to this source, not all subsequent backups.
		attemptInfo := info
		output, disconnected := p.transcode(w, r, source, attemptInfo, label, index > 0)
		if !output && !disconnected && r.Context().Err() == nil && hardwareEncoder(attemptInfo.Encoder) {
			p.record(attemptInfo, "warning", "Hardwarový převod selhal, zkouším software · "+label)
			attemptInfo.Encoder = "software"
			output, disconnected = p.transcode(w, r, source, attemptInfo, label, index > 0)
		}
		started = started || output
		if disconnected || r.Context().Err() != nil {
			return
		}
		// One explicit retry of an interrupted main stream before trying
		// backups. The previous FFmpeg has already exited, so this does not
		// require a second concurrent provider connection.
		if index == 0 && output && len(session.sources) > 1 {
			p.record(attemptInfo, "warning", "Zkouším obnovit hlavní zdroj před přepnutím na zálohu.")
			_, disconnected = p.transcode(w, r, source, attemptInfo, label, true)
			if disconnected || r.Context().Err() != nil {
				return
			}
		}
		// Preserve the legacy direct URL fallback only if the response has
		// never started, and only after retrying the original via FFmpeg.
		if source.finalFallback && !started && session.info.Client == "Externí přehrávač" {
			p.redirectOriginal(w, r, session.info, source)
			return
		}
	}
	if !started && r.Context().Err() == nil {
		w.Header().Del("Content-Type")
		http.Error(w, "Stream se nepodařilo převést", http.StatusBadGateway)
	}
}

func transcodeSourceLabel(source streamSource, index int) string {
	if source.finalFallback {
		return "opětovný pokus o hlavní zdroj"
	}
	return sourceLabel(index)
}

type ffmpegLogTail []byte

func (tail *ffmpegLogTail) Write(data []byte) (int, error) {
	const limit = 4096
	n := len(data)
	if n >= limit {
		*tail = append((*tail)[:0], data[n-limit:]...)
	} else {
		keep := min(len(*tail), limit-n)
		*tail = append(append((*tail)[:0], (*tail)[len(*tail)-keep:]...), data...)
	}
	return n, nil
}

func (p *playbackManager) transcode(w http.ResponseWriter, r *http.Request, source streamSource, info playbackInfo, label string, resume bool) (started, disconnected bool) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	headers := "User-Agent: " + cleanLine(firstValue(source.agent, r.UserAgent(), "LadimTV")) + "\r\n"
	if source.referer != "" {
		headers += "Referer: " + cleanLine(source.referer) + "\r\n"
	}
	args := ffmpegArgs(source, info, headers, p.ffmpegReconnect, resume)
	command := exec.CommandContext(ctx, p.ffmpeg, args...)
	var diagnostics ffmpegLogTail
	command.Stderr = &diagnostics
	command.WaitDelay = 2 * time.Second
	output, err := command.StdoutPipe()
	if err == nil {
		err = command.Start()
	}
	if err != nil {
		if r.Context().Err() == nil {
			p.record(info, "error", "FFmpeg se nepodařilo spustit: "+upstreamReason(err))
		}
		return false, false
	}
	timedReader := &streamReader{reader: output, cancel: cancel}
	reader := bufio.NewReader(timedReader)
	_, readErr := reader.Peek(1)
	if readErr == nil {
		started = true
		// Give FFmpeg time for a bounded reconnect after playback begins.
		timedReader.idle = 25 * time.Second
		p.record(info, "info", "Převod spuštěn · "+label)
		disconnected, readErr = copyLive(w, reader)
	}
	if disconnected || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		cancel()
	}
	waitErr := command.Wait()
	if !disconnected && r.Context().Err() == nil {
		reason := "zdroj ukončil stream"
		if waitErr != nil {
			reason = upstreamReason(waitErr)
			if ctx.Err() != nil {
				reason = "vypršel časový limit při čtení výstupu FFmpeg"
			}
		} else if !started {
			reason = "FFmpeg nevytvořil výstup"
		}
		detail := string(diagnostics)
		if source.agent != "" {
			detail = strings.ReplaceAll(detail, source.agent, "[user agent]")
		}
		lines := strings.Split(strings.TrimSpace(detail), "\n")
		detail = playbackDiagnostic(strings.Join(lines[max(0, len(lines)-4):], " "))
		if detail != "" {
			reason += " · " + detail
		}
		p.record(info, "error", "Převod skončil · "+label+": "+reason)
	}
	return started, disconnected
}
