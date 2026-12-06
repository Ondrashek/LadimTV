package main

import (
	"context"
	"encoding/xml"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type programme struct {
	Start       time.Time `json:"start"`
	Stop        time.Time `json:"stop"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Category    string    `json:"category,omitempty"`
}

type localizedText struct {
	Lang  string `xml:"lang,attr"`
	Value string `xml:",chardata"`
}

func programmeText(values []localizedText) string {
	var fallback string
	for _, text := range values {
		value := strings.TrimSpace(text.Value)
		if value == "" {
			continue
		}
		fallback = firstValue(fallback, value)
		language := strings.ToLower(text.Lang)
		if language == "cs" || language == "ces" || language == "cze" || strings.HasPrefix(language, "cs-") {
			return value
		}
	}
	return fallback
}

func xmltvTime(value string) time.Time {
	value = strings.Join(strings.Fields(value), " ")
	for _, layout := range []string{"20060102150405 -0700", "20060102150405", "200601021504 -0700", "200601021504"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func (a *app) programmes(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	now := time.Now()
	result, err := a.readProgrammes(r.Context(), []string{id}, now, now.Add(24*time.Hour), 2000)
	if err != nil {
		if r.Context().Err() == nil {
			internal(w, err)
		}
		return
	}
	jsonResponse(w, 200, result[id])
}

func (a *app) programmeGrid(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	ids := strings.Split(query.Get("ids"), ",")
	if len(ids) > 24 {
		problem(w, 400, "vyberte nejvýše 24 kanálů")
		return
	}
	for _, id := range ids {
		if !channelID.MatchString(id) {
			problem(w, 400, "neplatný kanál v přehledu")
			return
		}
	}
	stamp, err := strconv.ParseInt(query.Get("from"), 10, 64)
	from := time.Unix(stamp, 0)
	now := time.Now()
	if err != nil || from.Before(now.Add(-7*24*time.Hour)) || from.After(now.Add(14*24*time.Hour)) {
		problem(w, 400, "neplatný začátek časové osy")
		return
	}
	result, err := a.readProgrammes(r.Context(), ids, from, from.Add(4*time.Hour), 96)
	if err != nil {
		if r.Context().Err() == nil {
			internal(w, err)
		}
		return
	}
	jsonResponse(w, 200, result)
}

func (a *app) guideSchedule(w http.ResponseWriter, r *http.Request) {
	if !a.canWatch(r) {
		problem(w, http.StatusUnauthorized, "Zadejte PIN playlistu.")
		return
	}
	query := r.URL.Query()
	start, startErr := strconv.ParseInt(query.Get("from"), 10, 64)
	stop, stopErr := strconv.ParseInt(query.Get("to"), 10, 64)
	from, end, now := time.Unix(start, 0), time.Unix(stop, 0), time.Now()
	// The browser sends the bounds of its local day, including clock changes.
	if startErr != nil || stopErr != nil || !end.After(from) || end.Sub(from) > 26*time.Hour ||
		from.Before(now.Add(-8*24*time.Hour)) || from.After(now.Add(15*24*time.Hour)) {
		problem(w, http.StatusBadRequest, "Neplatné datum TV programu.")
		return
	}
	a.mu.RLock()
	s := a.state
	lineup := makeLineup(s, false)
	files := a.guideFiles(s, lineup)
	a.mu.RUnlock()
	shows := make(map[string][]programme, len(lineup))
	for _, ch := range lineup {
		shows[ch.ID] = []programme{}
	}
	if err := readProgrammeFiles(r.Context(), files, from, end, 2000, shows); err != nil {
		if r.Context().Err() == nil {
			internal(w, err)
		}
		return
	}
	type schedule struct {
		Name       string      `json:"name"`
		Number     int         `json:"number"`
		Logo       string      `json:"logo,omitempty"`
		Programmes []programme `json:"programmes"`
	}
	result := make([]schedule, 0, len(lineup))
	for _, ch := range lineup {
		result = append(result, schedule{ch.Name, ch.Number, ch.Logo, shows[ch.ID]})
	}
	jsonResponse(w, http.StatusOK, result)
}

func (a *app) readProgrammes(ctx context.Context, ids []string, from, end time.Time, limit int) (map[string][]programme, error) {
	result := make(map[string][]programme, len(ids))
	for _, id := range ids {
		result[id] = []programme{}
	}
	a.mu.RLock()
	s := a.state
	index := indexGuides(s)
	var lineup []lineupChannel
	for _, ch := range s.Channels {
		if _, selected := result[ch.ID]; selected && !s.Edits[ch.ID].Hidden {
			lineup = append(lineup, lineupChannel{ID: ch.ID, Match: index.match(ch, s.Edits[ch.ID])})
		}
	}
	files := a.guideFiles(s, lineup)
	a.mu.RUnlock()
	if err := readProgrammeFiles(ctx, files, from, end, limit, result); err != nil {
		return nil, err
	}
	return result, nil
}

func readProgrammeFiles(ctx context.Context, files []guideFile, from, end time.Time, limit int, result map[string][]programme) error {
	defer func() {
		for _, feed := range files {
			feed.File.Close()
		}
	}()
	for _, feed := range files {
		if err := readProgrammeFeed(ctx, feed, from, end, limit, result); err != nil {
			return err
		}
	}
	for id, series := range result {
		sort.SliceStable(series, func(i, j int) bool { return series[i].Start.Before(series[j].Start) })
		for i := 0; i+1 < len(series); i++ {
			if series[i].Stop.IsZero() {
				series[i].Stop = series[i+1].Start
			}
		}
		filtered := series[:0]
		for _, entry := range series {
			if entry.Stop.IsZero() || entry.Stop.After(from) {
				filtered = append(filtered, entry)
			}
		}
		result[id] = filtered
	}
	return nil
}

func readProgrammeFeed(ctx context.Context, feed guideFile, from, end time.Time, limit int, result map[string][]programme) error {
	input, closeInput, err := openGuideInput(feed.File)
	if err != nil {
		return err
	}
	defer closeInput()
	return walkGuide(input, func(d *xml.Decoder, start xml.StartElement) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if start.Name.Local != "programme" {
			return d.Skip()
		}
		var channelID, startTime, stopTime string
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "channel":
				channelID = attr.Value
			case "start":
				startTime = attr.Value
			case "stop":
				stopTime = attr.Value
			}
		}
		picks := feed.Picks[channelID]
		if len(picks) == 0 {
			return d.Skip()
		}
		startAt, stopAt := xmltvTime(startTime), xmltvTime(stopTime)
		if startAt.IsZero() || !startAt.Before(end) || (!stopAt.IsZero() && !stopAt.After(from)) || (stopAt.IsZero() && startAt.Before(from.Add(-3*time.Hour))) {
			return d.Skip()
		}
		var entry struct {
			Titles       []localizedText `xml:"title"`
			Descriptions []localizedText `xml:"desc"`
			Alternate    []localizedText `xml:"description"`
			Categories   []localizedText `xml:"category"`
		}
		if err := d.DecodeElement(&entry, &start); err != nil {
			return err
		}
		if title := programmeText(entry.Titles); title != "" {
			description := firstValue(programmeText(entry.Descriptions), programmeText(entry.Alternate))
			item := programme{startAt, stopAt, title, description, programmeText(entry.Categories)}
			for _, id := range picks {
				if len(result[id]) < limit {
					result[id] = append(result[id], item)
				}
			}
		}
		return nil
	})
}
