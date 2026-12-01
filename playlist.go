package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type channel struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	URL   string            `json:"url"`
	Attrs map[string]string `json:"attrs"`
	Extra []string          `json:"extra,omitempty"`
}

type channelEdit struct {
	Name     string `json:"name"`
	Group    string `json:"group"`
	Logo     string `json:"logo"`
	NoLogo   bool   `json:"noLogo,omitempty"`
	Order    int    `json:"order"`
	Hidden   bool   `json:"hidden"`
	EPG      string `json:"epg"`
	Number   int    `json:"number"`
	Position int    `json:"position"`
	Backup   string `json:"backup"`            // legacy single backup
	Backups  string `json:"backups,omitempty"` // ordered comma-separated IDs
	New      bool   `json:"new,omitempty"`
	Quality  string `json:"quality,omitempty"`
	Broken   bool   `json:"broken"`
	Note     string `json:"note"`
}

var m3uAttribute = regexp.MustCompile(`([A-Za-z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s]+))`)

func hashID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:12])
}

func httpURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(value, "\r\n\t") {
		return nil, errors.New("zadejte úplnou adresu HTTP nebo HTTPS")
	}
	return u, nil
}

func parsePlaylist(input io.Reader, base *url.URL) ([]channel, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 256*1024)
	var channels []channel
	var pending *channel
	seenHeader := false
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		if line == "" {
			continue
		}
		if !seenHeader {
			if line != "#EXTM3U" && !strings.HasPrefix(line, "#EXTM3U ") {
				return nil, errors.New("soubor nezačíná hlavičkou #EXTM3U")
			}
			seenHeader = true
			continue
		}
		switch {
		case strings.HasPrefix(line, "#EXT-X-"):
			return nil, errors.New("adresa vede na HLS manifest jednoho videa. Zadejte adresu seznamu IPTV kanálů")
		case strings.HasPrefix(line, "#EXTINF:"):
			pending = parseExtinf(strings.TrimPrefix(line, "#EXTINF:"))
		case pending == nil:
			continue
		case strings.HasPrefix(line, "#EXTGRP:"):
			if pending.Attrs["group-title"] == "" {
				pending.Attrs["group-title"] = strings.TrimSpace(strings.TrimPrefix(line, "#EXTGRP:"))
			}
		case strings.HasPrefix(line, "#"):
			pending.Extra = append(pending.Extra, line)
		default:
			if stream := resolveURL(base, line); stream != "" {
				pending.URL = stream
				pending.Name = firstValue(pending.Name, pending.Attrs["tvg-name"], "Kanál "+strconv.Itoa(len(channels)+1))
				pending.Attrs["tvg-logo"] = resolveURL(base, pending.Attrs["tvg-logo"])
				channels = append(channels, *pending)
			}
			pending = nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.New("playlist se nepodařilo přečíst")
	}
	if len(channels) == 0 {
		return nil, errors.New("playlist neobsahuje žádné čitelné kanály")
	}
	assignChannelIDs(channels)
	return channels, nil
}

func parseExtinf(value string) *channel {
	attrs, name := value, ""
	var quote rune
	for index, char := range value {
		if quote != 0 {
			if char == quote {
				quote = 0
			}
		} else if char == '"' || (char == '\'' && index > 0 && value[index-1] == '=') {
			quote = char
		} else if char == ',' {
			attrs, name = value[:index], strings.TrimSpace(value[index+1:])
			break
		}
	}
	result := &channel{Name: name, Attrs: map[string]string{}}
	for _, match := range m3uAttribute.FindAllStringSubmatch(attrs, -1) {
		result.Attrs[strings.ToLower(match[1])] = firstValue(match[2], match[3], match[4])
	}
	return result
}

func resolveURL(base *url.URL, value string) string {
	if value == "" || strings.ContainsAny(value, "\r\n\t") {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		if u.Host != "" {
			return value
		}
		return ""
	}
	if base == nil {
		return ""
	}
	return base.ResolveReference(u).String()
}

// A uniquely identifiable stream keeps its edits if the provider changes its name or group.
func preserveChannelIDs(previous, incoming []channel) {
	if len(previous) == 0 {
		return
	}
	key := func(item channel) string {
		u, err := url.Parse(item.URL)
		if err != nil {
			return ""
		}
		return u.Host + u.EscapedPath()
	}
	oldIDs, newIDs := map[string]bool{}, map[string]bool{}
	oldStreams, counts := map[string]string{}, map[string]int{}
	for _, ch := range previous {
		oldIDs[ch.ID] = true
		stream := key(ch)
		if _, exists := oldStreams[stream]; exists {
			oldStreams[stream] = ""
		} else {
			oldStreams[stream] = ch.ID
		}
	}
	for _, ch := range incoming {
		newIDs[ch.ID] = true
		counts[key(ch)]++
	}
	for i, ch := range incoming {
		stream := key(ch)
		id := oldStreams[stream]
		if stream != "" && counts[stream] == 1 && id != "" && !oldIDs[ch.ID] && !newIDs[id] {
			incoming[i].ID = id
		}
	}
}

func assignChannelIDs(channels []channel) {
	keys := make([]string, len(channels))
	counts := map[string]int{}
	for index, item := range channels {
		key := item.Attrs["tvg-id"] + "\x00" + strings.ToLower(item.Name) + "\x00" + item.Attrs["group-title"]
		keys[index] = key
		counts[key]++
	}
	used := map[string]int{}
	for index, key := range keys {
		if counts[key] > 1 {
			u, err := url.Parse(channels[index].URL)
			if err == nil {
				key += "\x00" + path.Base(u.Path)
			}
		}
		used[key]++
		channels[index].ID = hashID(key + "\x00" + strconv.Itoa(used[key]))
	}
}

func firstValue(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

var lettersWithoutAccents = strings.NewReplacer(
	"á", "a", "ä", "a", "č", "c", "ď", "d", "é", "e", "ě", "e", "í", "i", "ĺ", "l", "ľ", "l",
	"ň", "n", "ó", "o", "ô", "o", "ř", "r", "ŕ", "r", "š", "s", "ť", "t", "ú", "u", "ů", "u", "ý", "y", "ž", "z",
)

func normalizedName(value string) string {
	value = lettersWithoutAccents.Replace(strings.ToLower(value))
	return strings.Map(func(char rune) rune {
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			return char
		}
		return -1
	}, value)
}

func withoutQuality(value string) string {
	words := strings.FieldsFunc(value, func(char rune) bool { return !unicode.IsLetter(char) && !unicode.IsNumber(char) })
	if len(words) > 1 {
		switch strings.ToLower(words[len(words)-1]) {
		case "sd", "hd", "fhd", "uhd", "4k", "720p", "1080p", "2160p":
			return normalizedName(strings.Join(words[:len(words)-1], ""))
		}
	}
	return normalizedName(value)
}

func writePlaylist(output io.Writer, entries []lineupChannel, guideURL string, streamURL func(channel) string) error {
	w := bufio.NewWriter(output)
	fmt.Fprintf(w, "#EXTM3U x-tvg-url=\"%s\" url-tvg=\"%s\"\n", m3uValue(guideURL), m3uValue(guideURL))
	for _, item := range entries {
		stream := streamURL(item.Channel)
		direct := stream == item.Channel.URL
		fmt.Fprint(w, "#EXTINF:-1")
		if item.Edit.EPG != "-" {
			fmt.Fprintf(w, " tvg-id=\"ln-%s\"", item.ID)
		}
		if !item.Edit.NoLogo {
			fmt.Fprintf(w, " tvg-logo=\"%s\"", m3uValue(item.Logo))
		}
		fmt.Fprintf(w, " tvg-name=\"%s\" group-title=\"%s\" tvg-chno=\"%d\"", m3uValue(item.Name), m3uValue(item.Group), item.Number)
		for _, key := range []string{"tvg-shift", "catchup", "catchup-days", "catchup-source", "catchup-correction", "timeshift", "radio", "tvg-type"} {
			if !direct && (strings.HasPrefix(key, "catchup") || key == "timeshift") {
				continue
			}
			if value := item.Channel.Attrs[key]; value != "" {
				fmt.Fprintf(w, " %s=\"%s\"", key, m3uValue(value))
			}
		}
		fmt.Fprintf(w, ",%s\n", cleanLine(item.Name))
		if direct {
			for _, directive := range item.Channel.Extra {
				fmt.Fprintln(w, cleanLine(directive))
			}
		}
		fmt.Fprintln(w, stream)
	}
	return w.Flush()
}

func cleanLine(value string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(value)
}

func m3uValue(value string) string {
	return strings.ReplaceAll(cleanLine(value), `"`, "'")
}
