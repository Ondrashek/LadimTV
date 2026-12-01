package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ffmpegDeviceStatus struct {
	Path       string `json:"path"`
	Accessible bool   `json:"accessible"`
	Error      string `json:"error,omitempty"`
}

// Check the device as the actual package user, not as root or the browser.
func inspectRenderDevice(path string) ffmpegDeviceStatus {
	d := ffmpegDeviceStatus{Path: path}
	if !renderDevice.MatchString(path) {
		d.Error = "Neplatná cesta render zařízení"
		return d
	}
	info, err := os.Stat(path)
	if err == nil && info.Mode()&os.ModeCharDevice == 0 {
		err = fmt.Errorf("not a character device")
	}
	if err == nil {
		var f *os.File
		f, err = os.OpenFile(path, os.O_RDWR, 0)
		if err == nil {
			f.Close()
		}
	}
	if err != nil {
		d.Error = err.Error()
	} else {
		d.Accessible = true
	}
	return d
}
func renderDevices() []ffmpegDeviceStatus {
	paths, _ := filepath.Glob("/dev/dri/renderD*")
	result := make([]ffmpegDeviceStatus, 0, len(paths))
	for _, path := range paths {
		if renderDevice.MatchString(path) {
			result = append(result, inspectRenderDevice(path))
		}
	}
	return result
}
func chooseRenderDevice(path string) (string, error) {
	if path != "" {
		d := inspectRenderDevice(path)
		if d.Accessible {
			return path, nil
		}
		return "", fmt.Errorf("%s: %s", path, d.Error)
	}
	devices := renderDevices()
	for _, d := range devices {
		if d.Accessible {
			return d.Path, nil
		}
	}
	if len(devices) > 0 {
		return "", fmt.Errorf("%s: %s", devices[0].Path, devices[0].Error)
	}
	return "", fmt.Errorf("Nenalezeno žádné zařízení /dev/dri/renderD*")
}
func (a *app) getFFmpegDevices(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, map[string]any{"devices": renderDevices(), "ffmpeg": a.play.ffmpeg != ""})
}
func hardwareInitArgs(encoder, device string) []string {
	args := []string{"-init_hw_device", "vaapi=va:" + device}
	if encoder == "qsv" {
		return append(args, "-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs")
	}
	return append(args, "-filter_hw_device", "va")
}
func hardwareProbeArgs(encoder, device string) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	args = append(args, hardwareInitArgs(encoder, device)...)
	args = append(args, "-f", "lavfi", "-i", "color=c=black:s=128x128:r=25", "-vf", "format=nv12,hwupload=extra_hw_frames=64", "-c:v", "h264_"+encoder, "-frames:v", "2", "-f", "null", "-")
	return args
}
func (a *app) testFFmpegDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Encoder string `json:"encoder"`
		Device  string `json:"device"`
	}
	if err := decodeJSON(r.Body, &req, 4096); err != nil || !hardwareEncoder(req.Encoder) || (req.Device != "" && !renderDevice.MatchString(req.Device)) {
		problem(w, 400, "Neplatný enkodér nebo zařízení")
		return
	}
	if a.play.ffmpeg == "" {
		problem(w, 400, "FFmpeg není dostupný")
		return
	}
	device, err := chooseRenderDevice(req.Device)
	if err != nil {
		jsonResponse(w, 200, map[string]any{"ok": false, "device": req.Device, "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var output ffmpegLogTail
	cmd := exec.CommandContext(ctx, a.play.ffmpeg, hardwareProbeArgs(req.Encoder, device)...)
	cmd.Stderr = &output
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			detail = err.Error()
		}
		if ctx.Err() != nil {
			detail = ctx.Err().Error() + " · " + detail
		}
		jsonResponse(w, 200, map[string]any{"ok": false, "device": device, "error": detail})
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true, "device": device})
}
