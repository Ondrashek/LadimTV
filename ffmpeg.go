package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func ffmpegCandidates(dataDir, override string) []string {
	if override != "" {
		return []string{override}
	}
	candidates := []string{filepath.Join(dataDir, "ffmpeg")}
	for _, name := range []string{"ffmpeg8", "ffmpeg7", "ffmpeg6", "ffmpeg5", "ffmpeg4"} {
		candidates = append(candidates, "/var/packages/"+name+"/target/bin/ffmpeg", "/usr/local/bin/"+name, name)
	}
	return append(candidates, "ffmpeg")
}

func checkFFmpeg(ctx context.Context, executable string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	help, err := exec.CommandContext(ctx, executable, "-hide_banner", "-h", "protocol=http").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ověření protokolu HTTP: %w", err)
	}
	if !ffmpegListingContains(help, 0, "-headers") {
		return nil, errors.New("binárka nepodporuje HTTP vstup s vlastními hlavičkami")
	}
	encoders, err := exec.CommandContext(ctx, executable, "-hide_banner", "-encoders").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ověření enkodérů: %w", err)
	}
	if !ffmpegListingContains(encoders, 1, "libx264") || !ffmpegListingContains(encoders, 1, "aac") {
		return nil, errors.New("chybí enkodér libx264 nebo AAC")
	}
	return ffmpegReconnectArgs(help), nil
}

// Older DSM FFmpeg builds may not support all HTTP reconnect options.
func ffmpegReconnectArgs(help []byte) []string {
	var args []string
	// Do not enable automatic reconnect at EOF: a finished HLS segment or
	// a finite HTTP response must not be replayed as if it were live.
	for _, option := range [][2]string{{"-reconnect", "1"}, {"-reconnect_streamed", "1"}, {"-reconnect_on_network_error", "1"}, {"-reconnect_on_http_error", "5xx"}, {"-reconnect_delay_max", "2"}, {"-reconnect_max_retries", "2"}, {"-reconnect_delay_total_max", "4"}, {"-respect_retry_after", "0"}} {
		if ffmpegListingContains(help, 0, option[0]) {
			args = append(args, option[0], option[1])
		}
	}
	return args
}

func ffmpegListingContains(output []byte, column int, value string) bool {
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) > column && fields[column] == value {
			return true
		}
	}
	return false
}

func (a *app) configureFFmpeg(override string) {
	info := playbackInfo{Client: "Systém", Mode: modeFFmpeg}
	checked := make(map[string]bool)
	for _, candidate := range ffmpegCandidates(a.dir, override) {
		executable, err := exec.LookPath(candidate)
		if err != nil {
			if override != "" {
				a.play.record(info, "error", "FFmpeg nelze spustit: "+err.Error())
			}
			continue
		}
		key, err := filepath.EvalSymlinks(executable)
		if err != nil {
			key = executable
		}
		if checked[key] {
			continue
		}
		checked[key] = true
		reconnect, err := checkFFmpeg(a.ctx, executable)
		if err != nil {
			a.play.record(info, "error", "Nepoužitelný FFmpeg "+executable+": "+err.Error())
			continue
		}
		a.play.ffmpeg = executable
		a.play.ffmpegReconnect = reconnect
		a.play.record(info, "info", "Vybrán FFmpeg: "+executable)
		return
	}
}
