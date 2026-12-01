package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	seznamSourceID = "seznam"
	seznamAPI      = "https://tv.seznam.cz/api"
	seznamAccept   = "application/vnd.seznam.tv.api+hal+json;profile=web;version=1"
	// Public web-client header, as used by the TV website's API consumer.
	seznamWebKey = "4b48603a7d3ac5deab5399142aac923a"
	seznamBatch  = 15
	seznamPause  = 300 * time.Millisecond
)

var seznamSource = guideSource{Name: "Seznam.cz (integrované EPG)", URL: "seznam://tv.seznam.cz"}

type seznamSettings struct {
	Calendar     calendarRefresh `json:"calendar"`
	Enabled      bool            `json:"enabled"`
	Days         int             `json:"days"`
	RefreshHours int             `json:"refreshHours"`
	APIKey       string          `json:"apiKey,omitempty"`
}

func (s *seznamSettings) defaults() {
	if s.Days == 0 {
		s.Days = 7
		s.RefreshHours = 12
	}
}
func (s seznamSettings) validate() error {
	if err := s.Calendar.validate(); err != nil {
		return err
	}
	if s.Days < 1 || s.Days > 14 || s.RefreshHours < 0 || s.RefreshHours > 168 || len(s.APIKey) > 256 || strings.ContainsAny(s.APIKey, "\r\n") {
		return errors.New("Seznam EPG: zvolte 1–14 dní, interval 0–168 hodin a platnou API hlavičku")
	}
	return nil
}
func (s settings) allGuides() []guideSource {
	result := append([]guideSource(nil), s.Guides...)
	if s.Seznam.Enabled {
		result = append(result, seznamSource)
	}
	return result
}
func seznamDue(s state, now time.Time) bool {
	cfg := s.Settings.Seznam
	return cfg.Enabled && cfg.Calendar.due(s.LastSeznamAttempt, now, cfg.RefreshHours)
}

type seznamChannel struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	AltName string `json:"alt_name"`
	Icon    string `json:"icon"`
}
type seznamBroadcast struct {
	Embedded struct {
		Channels []seznamChannel `json:"tv:channel"`
	} `json:"_embedded"`
}
type seznamProgramme struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Start       int64  `json:"time_from"`
	Stop        int64  `json:"time_to"`
	Description string `json:"short_description"`
	Type        string `json:"type"`
	Year        int    `json:"year"`
	Premiere    bool   `json:"premiere"`
	Pictures    []struct {
		URL string `json:"url"`
	} `json:"pictures"`
}

// The API sometimes serializes a collection as an object instead of an array.
// Accept a single programme, an empty object, or an object keyed by numeric IDs.
// Unexpected shapes remain errors rather than silently discarding programme data.
type seznamProgrammes []seznamProgramme

func (p *seznamProgrammes) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	*p = nil
	if bytes.Equal(data, []byte("null")) {
		return nil
	}
	if len(data) == 0 {
		return errors.New("prázdná hodnota tv:programme")
	}
	switch data[0] {
	case '[':
		var list []seznamProgramme
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*p = list
		return nil
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if len(fields) == 0 {
			return nil
		}
		if _, single := fields["time_from"]; single {
			var item seznamProgramme
			if err := json.Unmarshal(data, &item); err != nil {
				return err
			}
			*p = seznamProgrammes{item}
			return nil
		}
		list := make([]seznamProgramme, 0, len(fields))
		for key, raw := range fields {
			if _, err := strconv.ParseUint(key, 10, 64); err != nil {
				return errors.New("neznámý formát objektu tv:programme")
			}
			var item seznamProgramme
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			if item.Start == 0 || item.Stop == 0 || item.Name == "" {
				return errors.New("neplatný pořad v objektu tv:programme")
			}
			list = append(list, item)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Start != list[j].Start {
				return list[i].Start < list[j].Start
			}
			return list[i].ID < list[j].ID
		})
		*p = list
		return nil
	default:
		return errors.New("tv:programme není pole, objekt ani null")
	}
}

type seznamSchedule struct {
	Embedded struct {
		Channel    seznamChannel    `json:"tv:channel"`
		Programmes seznamProgrammes `json:"tv:programme"`
	} `json:"_embedded"`
}
type seznamSchedules struct {
	Embedded struct {
		Schedules []seznamSchedule `json:"tv:schedule"`
	} `json:"_embedded"`
	Links struct {
		Self struct {
			Href string `json:"href"`
		} `json:"self"`
		Schedules []struct {
			Href string `json:"href"`
		} `json:"tv:schedule"`
	} `json:"_links"`
}
type seznamIcon struct {
	Src string `xml:"src,attr"`
}
type seznamXMLChannel struct {
	XMLName xml.Name    `xml:"channel"`
	ID      string      `xml:"id,attr"`
	Names   []string    `xml:"display-name"`
	Icon    *seznamIcon `xml:"icon,omitempty"`
}
type seznamXMLProgramme struct {
	XMLName  xml.Name    `xml:"programme"`
	Start    string      `xml:"start,attr"`
	Stop     string      `xml:"stop,attr"`
	Channel  string      `xml:"channel,attr"`
	Title    string      `xml:"title"`
	Desc     string      `xml:"desc,omitempty"`
	Date     string      `xml:"date,omitempty"`
	Category string      `xml:"category,omitempty"`
	Icon     *seznamIcon `xml:"icon,omitempty"`
	Premiere *struct{}   `xml:"premiere,omitempty"`
}

func seznamImage(raw string) *seznamIcon {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	if _, err := httpURL(raw); err != nil {
		return nil
	}
	return &seznamIcon{raw}
}
func seznamXMLTime(t int64) string { return time.Unix(t, 0).UTC().Format("20060102150405 -0700") }

// Only the fixed API host is contacted in production. Refuse redirects to avoid leaking headers.
func seznamClient(client *http.Client) *http.Client {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
func seznamGet(ctx context.Context, client *http.Client, address, key string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", seznamAccept)
	req.Header.Set("Accept-Language", "cs")
	req.Header.Set("Referer", "https://tv.seznam.cz/")
	req.Header.Set("User-Agent", "LadimTV/1.8 EPG")
	req.Header.Set("api-password", firstValue(key, seznamWebKey))
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Seznam EPG: požadavek selhal: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Seznam EPG: HTTP %d", resp.StatusCode)
	}
	if err := decodeJSON(resp.Body, dest, 32<<20); err != nil {
		return fmt.Errorf("Seznam EPG: neplatná JSON odpověď: %w", err)
	}
	return nil
}
func seznamWait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (a *app) refreshSeznam(cfg seznamSettings, trigger string) (guideCache, error) {
	return a.grabSeznam(cfg, seznamAPI, time.Now(), seznamPause, func(level, message string) { a.recordSeznam(trigger, level, message) })
}

// Stream XMLTV into the same gzip cache used by external providers. Commit only after all HTTP batches succeed.
func (a *app) grabSeznam(cfg seznamSettings, base string, now time.Time, delay time.Duration, reports ...func(string, string)) (guideCache, error) {
	report := func(level, msg string) {
		for _, f := range reports {
			f(level, msg)
		}
	}
	cfg.defaults()
	if err := cfg.validate(); err != nil {
		return guideCache{}, err
	}
	client := seznamClient(a.client)
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Minute)
	defer cancel()
	var catalog seznamBroadcast
	if err := seznamGet(ctx, client, base+"/broadcast", cfg.APIKey, &catalog); err != nil {
		return guideCache{}, fmt.Errorf("/broadcast: %w", err)
	}
	if len(catalog.Embedded.Channels) == 0 || len(catalog.Embedded.Channels) > 5000 {
		return guideCache{}, errors.New("Seznam EPG: prázdný nebo příliš velký katalog")
	}
	loc, err := time.LoadLocation("Europe/Prague")
	if err != nil {
		return guideCache{}, err
	}
	local := now.In(loc)
	from := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	until := from.AddDate(0, 0, cfg.Days)
	ids := make([]string, 0, len(catalog.Embedded.Channels))
	channels := make([]guideChannel, 0, len(catalog.Embedded.Channels))
	seenChannels := map[int]bool{}
	for _, ch := range catalog.Embedded.Channels {
		if ch.ID <= 0 || strings.TrimSpace(ch.Name) == "" || seenChannels[ch.ID] {
			continue
		}
		seenChannels[ch.ID] = true
		id := strconv.Itoa(ch.ID)
		ids = append(ids, id)
		names := []string{ch.Name}
		if ch.AltName != "" && ch.AltName != ch.Name {
			names = append(names, ch.AltName)
		}
		c := guideChannel{ID: id, Names: names}
		if icon := seznamImage(ch.Icon); icon != nil {
			c.Icon = icon.Src
		}
		channels = append(channels, c)
	}
	if len(ids) == 0 {
		return guideCache{}, errors.New("Seznam EPG: katalog neobsahuje platné stanice")
	}
	report("info", fmt.Sprintf("Katalog /broadcast: %d stanic. Rozsah %s až %s (konec nezahrnut).", len(ids), from.Format("2.1.2006"), until.Format("2.1.2006")))
	name := "guide-" + randomSecret() + ".xml.gz"
	count := 0
	covered := map[string]bool{}
	var coverageUntil time.Time
	err = atomicWrite(filepath.Join(a.dir, "epg", name), func(w io.Writer) error {
		gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		defer gz.Close()
		if _, err := io.WriteString(gz, xml.Header); err != nil {
			return err
		}
		encoder := xml.NewEncoder(gz)
		root := xml.StartElement{Name: xml.Name{Local: "tv"}, Attr: []xml.Attr{{Name: xml.Name{Local: "generator-info-name"}, Value: "LadimTV / Seznam.cz"}}}
		if err := encoder.EncodeToken(root); err != nil {
			return err
		}
		for _, ch := range channels {
			if err := encoder.Encode(seznamXMLChannel{ID: ch.ID, Names: ch.Names, Icon: seznamImage(ch.Icon)}); err != nil {
				return err
			}
		}
		// One ID per broadcast event, scoped by channel; keep a fallback for events without IDs.
		type eventKey struct {
			channel   string
			id, start int64
			title     string
		}
		seen := map[eventKey]bool{}
		for day := from; day.Before(until); day = day.AddDate(0, 0, 1) {
			dayEnd := day.AddDate(0, 0, 1)
			dayCount := count
			dayCovered := map[string]bool{}
			report("info", fmt.Sprintf("%s: stahuji %d dávek programu.", day.Format("2.1.2006"), (len(ids)+seznamBatch-1)/seznamBatch))
			for offset := 0; offset < len(ids); offset += seznamBatch {
				if err := seznamWait(ctx, delay); err != nil {
					return err
				}
				batch := ids[offset:min(offset+seznamBatch, len(ids))]
				requested := map[string]bool{}
				for _, id := range batch {
					requested[id] = true
				}
				// Keep literal commas (some clients report rejection of percent-encoded commas).
				q := url.Values{"timestamp_from": {strconv.FormatInt(day.Unix(), 10)}, "timestamp_to": {strconv.FormatInt(dayEnd.Unix(), 10)}}
				address := base + "/schedules?channel_ids=" + strings.Join(batch, ",") + "&" + q.Encode()
				var schedule seznamSchedules
				if err := seznamGet(ctx, client, address, cfg.APIKey, &schedule); err != nil {
					return fmt.Errorf("%s, dávka %d: %w", day.Format("2.1.2006"), offset/seznamBatch+1, err)
				}
				if schedule.Embedded.Schedules == nil && !(strings.HasPrefix(schedule.Links.Self.Href, "/schedules?") && len(schedule.Links.Schedules) == 0) {
					return fmt.Errorf("%s, dávka %d: Seznam EPG: chybí seznam pořadů tv:schedule", day.Format("2.1.2006"), offset/seznamBatch+1)
				}
				for _, entry := range schedule.Embedded.Schedules {
					id := strconv.Itoa(entry.Embedded.Channel.ID)
					if !requested[id] {
						continue
					}
					for _, p := range entry.Embedded.Programmes {
						if p.Start <= 0 || p.Stop <= p.Start || p.Stop <= from.Unix() || p.Start >= until.Unix() || strings.TrimSpace(p.Name) == "" {
							continue
						}
						if p.Stop > day.Unix() && p.Start < dayEnd.Unix() {
							dayCovered[id] = true
						}
						k := eventKey{channel: id, id: p.ID}
						if p.ID == 0 {
							k.start = p.Start
							k.title = p.Name
						}
						if seen[k] {
							continue
						}
						seen[k] = true
						rec := seznamXMLProgramme{Start: seznamXMLTime(p.Start), Stop: seznamXMLTime(p.Stop), Channel: id, Title: p.Name, Desc: p.Description, Category: p.Type}
						if p.Year > 0 {
							rec.Date = strconv.Itoa(p.Year)
						}
						if len(p.Pictures) > 0 {
							rec.Icon = seznamImage(p.Pictures[0].URL)
						}
						if p.Premiere {
							rec.Premiere = &struct{}{}
						}
						if err := encoder.Encode(rec); err != nil {
							return err
						}
						count++
						covered[id] = true
						stop := time.Unix(p.Stop, 0)
						if stop.After(coverageUntil) {
							coverageUntil = stop
						}
					}
				}
			}
			level := "info"
			if len(dayCovered) < len(ids) {
				level = "warning"
			}
			report(level, fmt.Sprintf("%s: %d nových pořadů, %d/%d stanic s programem.", day.Format("2.1.2006"), count-dayCount, len(dayCovered), len(ids)))
		}
		if count == 0 {
			return errors.New("Seznam EPG: žádné pořady v požadovaném období; zachovávám poslední cache")
		}
		if err := encoder.EncodeToken(root.End()); err != nil {
			return err
		}
		if err := encoder.Flush(); err != nil {
			return err
		}
		return gz.Close()
	})
	if err != nil {
		return guideCache{}, err
	}
	return guideCache{File: name, Channels: channels, ProgrammeCount: count, CoveredChannels: len(covered), CoverageUntil: coverageUntil, sourceStatus: sourceStatus{Updated: time.Now()}}, nil
}

func (a *app) seznamStatus(s state) map[string]any {
	c := s.Guides[seznamSourceID]
	message := c.Error
	if jobError, ok := a.seznamJobError.Load().(string); ok && jobError != "" {
		message = jobError
	}
	return map[string]any{"updated": c.Updated, "error": message, "channelCount": len(c.Channels), "programmeCount": c.ProgrammeCount, "coveredChannels": c.CoveredChannels, "coverageUntil": c.CoverageUntil}
}

// Manual fetch starts a service-owned job; closing the browser does not cancel it.
func (a *app) startSeznamRefresh(source string) error {
	if !a.job.TryLock() {
		return errRefreshRunning
	}
	if !a.snapshot().Settings.Seznam.Enabled {
		a.job.Unlock()
		return errSourceMissing
	}
	a.seznamJobError.Store("")
	a.seznamProgress.Store("Čekám na spuštění aktualizace…")
	a.seznamRunning.Store(true)
	go func() {
		defer a.job.Unlock()
		defer a.seznamRunning.Store(false)
		if err := a.refreshSourceLocked(source, "Ruční"); err != nil && a.ctx.Err() == nil {
			a.seznamJobError.Store(err.Error())
			log.Printf("Seznam EPG: %v", err)
		}
	}()
	return nil
}
