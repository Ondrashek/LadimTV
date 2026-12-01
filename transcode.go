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
		if source.finalFallback && !started && session.info.Client == "Externí přehrávač" {
			p.redirectOriginal(w, r, session.info, source)
			return
		}
		output, disconnected := p.transcode(w, r, source, info, index)
		if !output && !disconnected && r.Context().Err() == nil && hardwareEncoder(info.Encoder) {
			p.record(info, "warning", "Hardwarový převod selhal, zkouším software · "+sourceLabel(index))
			info.Encoder = "software"
			output, disconnected = p.transcode(w, r, source, info, index)
		}
		if disconnected {
			return
		}
		started = started || output
	}
	if !started && r.Context().Err() == nil {
		w.Header().Del("Content-Type")
		http.Error(w, "Stream se nepodařilo převést", http.StatusBadGateway)
	}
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

func (p *playbackManager) transcode(w http.ResponseWriter, r *http.Request, source streamSource, info playbackInfo, index int) (started, disconnected bool) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	headers := "User-Agent: " + cleanLine(firstValue(source.agent, r.UserAgent(), "LadimTV")) + "\r\n"
	if source.referer != "" {
		headers += "Referer: " + cleanLine(source.referer) + "\r\n"
	}
	args := ffmpegArgs(source, info, headers)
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
	reader := bufio.NewReader(streamReader{output, cancel})
	_, readErr := reader.Peek(1)
	if readErr == nil {
		started = true
		p.record(info, "info", "Převod spuštěn · "+sourceLabel(index))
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
		p.record(info, "error", "Převod skončil · "+sourceLabel(index)+": "+reason)
	}
	return started, disconnected
}
