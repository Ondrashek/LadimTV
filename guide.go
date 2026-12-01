package main

import (
	"bufio"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

type guideSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type guideChannel struct {
	ID    string   `json:"id"`
	Names []string `json:"names"`
	Icon  string   `json:"icon,omitempty"`
}

type guideMatch struct {
	Key     string   `json:"key"`
	Source  string   `json:"source"`
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Icon    string   `json:"icon,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type lineupChannel struct {
	Channel       channel     `json:"-"`
	ID            string      `json:"id"`
	Number        int         `json:"number"`
	Kind          string      `json:"kind"`
	Name          string      `json:"name"`
	Group         string      `json:"group"`
	Logo          string      `json:"logo"`
	Edit          channelEdit `json:"edit"`
	Match         guideMatch  `json:"match"`
	OriginalName  string      `json:"originalName"`
	OriginalGroup string      `json:"originalGroup"`
	OriginalLogo  string      `json:"originalLogo"`
	StreamURL     string      `json:"streamUrl"`
	AudioOnly     bool        `json:"audioOnly,omitempty"`
}

type guideIndex struct {
	keys, ids, names, baseNames map[string]guideMatch
}

func sourceID(source guideSource) string {
	if source == seznamSource {
		return seznamSourceID
	}
	return hashID(source.URL)
}

func guideKey(source, id string) string { return source + ":" + id }

func indexGuides(s state) guideIndex {
	index := guideIndex{keys: map[string]guideMatch{}, ids: map[string]guideMatch{}, names: map[string]guideMatch{}, baseNames: map[string]guideMatch{}}
	for _, source := range s.Settings.allGuides() {
		sourceKey := sourceID(source)
		for _, ch := range s.Guides[sourceKey].Channels {
			key := guideKey(sourceKey, ch.ID)
			name := ch.ID
			if len(ch.Names) > 0 {
				name = firstValue(ch.Names[0], name)
			}
			match := guideMatch{Key: key, Source: source.Name, ID: ch.ID, Name: name, Icon: ch.Icon, Aliases: ch.Names}
			index.keys[key] = match
			// Seznam is available in the manual picker only, never automatic matching.
			if sourceKey == seznamSourceID {
				continue
			}
			addUnique(index.ids, strings.ToLower(ch.ID), match)
			for _, alias := range ch.Names {
				addUnique(index.names, normalizedName(alias), match)
				addUnique(index.baseNames, withoutQuality(alias), match)
			}
		}
	}
	return index
}

func addUnique(index map[string]guideMatch, key string, match guideMatch) {
	if key == "" {
		return
	}
	if previous, exists := index[key]; exists && previous.Key != match.Key {
		index[key] = guideMatch{}
	} else {
		index[key] = match
	}
}

func (idx guideIndex) match(ch channel, edit channelEdit) guideMatch {
	if edit.EPG != "" {
		return idx.keys[edit.EPG]
	}
	if match := idx.ids[strings.ToLower(ch.Attrs["tvg-id"])]; match.Key != "" {
		return match
	}
	names := []string{ch.Attrs["tvg-name"], ch.Name, edit.Name}
	for _, name := range names {
		if match := idx.names[normalizedName(name)]; match.Key != "" {
			return match
		}
	}
	for _, name := range names {
		if match := idx.baseNames[withoutQuality(name)]; match.Key != "" {
			return match
		}
	}
	return guideMatch{}
}

func openGuideInput(input io.Reader) (io.Reader, func() error, error) {
	buffer := bufio.NewReader(input)
	if magic, _ := buffer.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(buffer)
		if err != nil {
			return nil, nil, err
		}
		return gz, gz.Close, nil
	}
	return buffer, func() error { return nil }, nil
}

// walkGuide validates the root and walks its immediate children without loading the guide into memory.
func walkGuide(reader io.Reader, visit func(*xml.Decoder, xml.StartElement) error) error {
	d := xml.NewDecoder(reader)
	seenRoot, closedRoot := false, false
	for {
		token, err := d.Token()
		if err == io.EOF && closedRoot {
			return nil
		}
		if err != nil {
			return errors.New("neplatný nebo neúplný soubor XMLTV")
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch {
			case closedRoot:
				return errors.New("neplatný soubor XMLTV")
			case !seenRoot:
				if element.Name.Local != "tv" {
					return errors.New("zdroj XMLTV nemá kořenový element <tv>")
				}
				seenRoot = true
			default:
				if err := visit(d, element); err != nil {
					return err
				}
			}
		case xml.EndElement:
			closedRoot = true
		case xml.CharData:
			if text := strings.TrimSpace(string(element)); text != "" && text != "\ufeff" {
				return errors.New("neočekávaný text v souboru XMLTV")
			}
		}
	}
}

func scanGuide(input io.Reader, base *url.URL) ([]guideChannel, error) {
	var channels []guideChannel
	seen := map[string]bool{}
	err := walkGuide(input, func(d *xml.Decoder, start xml.StartElement) error {
		if start.Name.Local != "channel" {
			return d.Skip()
		}
		var raw struct {
			ID    string   `xml:"id,attr"`
			Names []string `xml:"display-name"`
			Icons []struct {
				Src string `xml:"src,attr"`
			} `xml:"icon"`
		}
		if err := d.DecodeElement(&raw, &start); err != nil {
			return errors.New("neplatný kanál v XMLTV")
		}
		if raw.ID == "" || seen[raw.ID] {
			return nil
		}
		if len(channels) >= 50000 {
			return errors.New("zdroj XMLTV překročil limit 50 000 kanálů")
		}
		seen[raw.ID] = true
		ch := guideChannel{ID: raw.ID, Names: raw.Names}
		if len(raw.Icons) > 0 {
			if logo := resolveURL(base, raw.Icons[0].Src); logo != "" {
				if _, err := httpURL(logo); err == nil {
					ch.Icon = logo
				}
			}
		}
		channels = append(channels, ch)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, errors.New("soubor XMLTV neobsahuje kanály")
	}
	return channels, nil
}

type guideFile struct {
	File  *os.File
	Picks map[string][]string
}

func writeGuide(w io.Writer, entries []lineupChannel, files []guideFile) error {
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	encoder := xml.NewEncoder(w)
	root := xml.StartElement{Name: xml.Name{Local: "tv"}, Attr: []xml.Attr{{Name: xml.Name{Local: "generator-info-name"}, Value: "LadímTV"}}}
	if err := encoder.EncodeToken(root); err != nil {
		return err
	}
	for _, ch := range entries {
		if ch.Edit.EPG == "-" {
			continue
		}
		record := struct {
			XMLName xml.Name `xml:"channel"`
			ID      string   `xml:"id,attr"`
			Name    string   `xml:"display-name"`
			Icon    *struct {
				Src string `xml:"src,attr"`
			} `xml:"icon,omitempty"`
		}{ID: "ln-" + ch.ID, Name: ch.Name}
		if ch.Logo != "" {
			record.Icon = &struct {
				Src string `xml:"src,attr"`
			}{ch.Logo}
		}
		if err := encoder.Encode(record); err != nil {
			return err
		}
	}
	for _, feed := range files {
		if err := writeProgrammes(encoder, feed); err != nil {
			return err
		}
	}
	if err := encoder.EncodeToken(root.End()); err != nil {
		return err
	}
	return encoder.Flush()
}

func writeProgrammes(w *xml.Encoder, feed guideFile) error {
	input, closeInput, err := openGuideInput(feed.File)
	if err != nil {
		return err
	}
	defer closeInput()
	return walkGuide(input, func(d *xml.Decoder, start xml.StartElement) error {
		if start.Name.Local != "programme" {
			return d.Skip()
		}
		for index, attribute := range start.Attr {
			if attribute.Name.Local != "channel" || attribute.Name.Space != "" {
				continue
			}
			ids := feed.Picks[attribute.Value]
			if len(ids) == 0 {
				break
			}
			var programme struct {
				Body string `xml:",innerxml"`
			}
			start = start.Copy()
			if err := d.DecodeElement(&programme, &start); err != nil {
				return fmt.Errorf("čtení pořadu XMLTV: %w", err)
			}
			for _, id := range ids {
				start.Attr[index].Value = "ln-" + id
				if err := w.EncodeElement(programme, start); err != nil {
					return err
				}
			}
			return nil
		}
		return d.Skip()
	})
}
