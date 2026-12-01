package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var renderDevice = regexp.MustCompile(`^/dev/dri/renderD[0-9]+$`)

func hardwareEncoder(encoder string) bool { return encoder == "vaapi" || encoder == "qsv" }
func validateFFmpegOptions(s settings) error {
	if s.FFmpegEncoder != "" && s.FFmpegEncoder != "software" && !hardwareEncoder(s.FFmpegEncoder) {
		return errors.New("Neplatný enkodér FFmpeg")
	}
	if s.FFmpegDevice != "" && !renderDevice.MatchString(s.FFmpegDevice) {
		return errors.New("Zadejte zařízení /dev/dri/renderD…")
	}
	return nil
}
func ffmpegArgs(source streamSource, info playbackInfo, headers string, reconnect []string, resume bool) []string {
	args := []string{"-nostdin", "-loglevel", "error", "-rw_timeout", "10000000", "-protocol_whitelist", "http,https,tcp,tls,crypto,httpproxy", "-headers", headers}
	args = append(args, reconnect...)
	// Only pass this demuxer-specific option for known HLS URLs. On a
	// plain MPEG-TS input FFmpeg rejects it as an unknown input option.
	if resume && source.kind == "hls" {
		args = append(args, "-live_start_index", "-1")
	}
	device := firstValue(info.Device, "/dev/dri/renderD128")
	if hardwareEncoder(info.Encoder) {
		args = append(args, hardwareInitArgs(info.Encoder, device)...)
	}
	if info.LowLatency {
		args = append(args, "-probesize", "1000000", "-analyzeduration", "1000000")
	}
	args = append(args, "-i", source.address, "-map", "0:V:0?", "-map", "0:a:0?")
	width, bitrate := 1280, "2200k"
	if info.Height == 480 {
		width, bitrate = 854, "1200k"
	}
	var filters []string
	if info.Height > 0 {
		filters = append(filters, fmt.Sprintf("scale=w='min(iw,%d)':h='min(ih,%d)':force_original_aspect_ratio=decrease:force_divisible_by=2", width, info.Height))
	}
	if hardwareEncoder(info.Encoder) {
		filters = append(filters, "format=nv12", "hwupload=extra_hw_frames=64")
	}
	if len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}
	switch info.Encoder {
	case "vaapi":
		args = append(args, "-c:v", "h264_vaapi", "-bf", "0")
	case "qsv":
		args = append(args, "-c:v", "h264_qsv", "-bf", "0", "-async_depth", "1")
	default:
		args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p")
	}
	args = append(args, "-force_key_frames", "expr:gte(t,n_forced*2)")
	if info.Height > 0 {
		args = append(args, "-b:v", bitrate, "-maxrate", bitrate, "-bufsize", bitrate)
	} else if hardwareEncoder(info.Encoder) {
		args = append(args, "-global_quality", "23")
	} else {
		args = append(args, "-crf", "23")
	}
	args = append(args, "-c:a", "aac", "-ac", "2", "-b:a", "128k", "-mpegts_flags", "+initial_discontinuity", "-flush_packets", "1")
	if info.LowLatency {
		args = append(args, "-muxdelay", "0", "-muxpreload", "0")
	}
	return append(args, "-f", "mpegts", "pipe:1")
}
