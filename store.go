package main

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPlaylist = 16 << 20
	maxGuide    = 256 << 20
	maxState    = 128 << 20
)

type settings struct {
	PlaylistURL       string          `json:"playlistUrl"`
	Guides            []guideSource   `json:"guides"`
	PlaylistCalendar  calendarRefresh `json:"playlistCalendar"`
	GuideCalendar     calendarRefresh `json:"guideCalendar"`
	RefreshHours      int             `json:"refreshHours"`
	GuideRefreshHours *int            `json:"guideRefreshHours,omitempty"`
	Seznam            seznamSettings  `json:"seznam"`
	BackupDaily       bool            `json:"backupDaily"`
	BackupKeep        int             `json:"backupKeep"`
	PlayerPIN         string          `json:"playerPin"`
	StreamLimit       int             `json:"streamLimit"`
	DirectPlayback    bool            `json:"directPlayback"`
	StreamHeight      int             `json:"streamHeight"`
	FFmpegEncoder     string          `json:"ffmpegEncoder,omitempty"`
	FFmpegDevice      string          `json:"ffmpegDevice,omitempty"`
	FFmpegLowLatency  bool            `json:"ffmpegLowLatency,omitempty"`
	WebTranscode      bool            `json:"webTranscode"`
}

type sourceStatus struct {
	Updated time.Time `json:"updated"`
	Error   string    `json:"error,omitempty"`
}

type guideCache struct {
	sourceStatus
	File            string         `json:"file,omitempty"`
	Channels        []guideChannel `json:"channels,omitempty"`
	ProgrammeCount  int            `json:"programmeCount,omitempty"`
	CoveredChannels int            `json:"coveredChannels,omitempty"`
	CoverageUntil   time.Time      `json:"coverageUntil,omitempty"`
}

type state struct {
	Settings          settings               `json:"settings"`
	Channels          []channel              `json:"channels"`
	Edits             map[string]channelEdit `json:"edits"`
	Guides            map[string]guideCache  `json:"guideCache,omitempty"`
	Playlist          sourceStatus           `json:"playlist"`
	PlaylistETag      string                 `json:"playlistETag,omitempty"`
	PlaylistModified  string                 `json:"playlistModified,omitempty"`
	PlayerToken       string                 `json:"playerToken"`
	LastAttempt       time.Time              `json:"lastAttempt"`
	LastGuideAttempt  time.Time              `json:"lastGuideAttempt"`
	LastSeznamAttempt time.Time              `json:"lastSeznamAttempt"`
}

type app struct {
	dir    string
	client *http.Client
	ctx    context.Context

	mu             sync.RWMutex
	state          state
	auth           credentials
	sessions       map[string]time.Time
	viewers        map[string]viewerSession
	loginTimes     []time.Time
	generation     uint64
	job            sync.Mutex
	seznamRunning  atomic.Bool
	seznamProgress atomic.Value
	lastLogPrune   time.Time
	seznamJournal  playbackLog
	seznamJobError atomic.Value // string, ephemeral errors outside source fetch
	backupJob      sync.Mutex
	play           playbackManager
	pinMu          sync.Mutex
	pinFailures    map[string]pinFailure
}

func openApp(ctx context.Context, dir string) (*app, error) {
	for _, name := range []string{"", "epg", "backups"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			return nil, err
		}
	}
	a := &app{
		dir: dir, ctx: ctx,
		client:      &http.Client{Timeout: 2 * time.Minute},
		sessions:    map[string]time.Time{},
		viewers:     map[string]viewerSession{},
		play:        newPlaybackManager(),
		pinFailures: make(map[string]pinFailure),
	}
	a.play.journal.path = filepath.Join(dir, "playback.log")
	a.seznamJournal.path = filepath.Join(dir, "epg-grabber.log")
	if err := readJSON(filepath.Join(dir, "state.json"), &a.state); errors.Is(err, os.ErrNotExist) {
		a.state = state{Settings: settings{BackupDaily: true, BackupKeep: 7, StreamLimit: 1, PlayerPIN: randomPIN()}, PlayerToken: randomSecret()}
		if err := a.saveState(a.state); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("načtení nastavení: %w", err)
	}
	if a.state.Settings.PlayerPIN == "" || a.state.Settings.StreamLimit == 0 || a.state.Settings.GuideRefreshHours == nil || a.state.Settings.Seznam.Days == 0 {
		next := a.state
		normalizePlaybackSettings(&next.Settings)
		next.Settings.Seznam.defaults()
		if next.Settings.GuideRefreshHours == nil {
			hours := next.Settings.RefreshHours
			next.Settings.GuideRefreshHours = &hours
			next.LastGuideAttempt = next.LastAttempt
		}
		if err := a.saveState(next); err != nil {
			return nil, err
		}
	}
	if err := readJSON(filepath.Join(dir, "auth.json"), &a.auth); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("načtení přihlášení: %w", err)
	}
	// Keep earlier single-backup settings, adopting the new ordered list.
	migrated := false
	next := a.state
	next.Edits = cloneEdits(next.Edits)
	for id, e := range next.Edits {
		if e.Backup != "" && e.Backups == "" {
			e.Backups = e.Backup
			e.Backup = ""
			next.Edits[id] = e
			migrated = true
		}
	}
	if migrated {
		if err := a.saveState(next); err != nil {
			return nil, err
		}
	}
	a.cleanupGuides()
	return a, nil
}

func randomSecret() string {
	var value [32]byte
	rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:])
}

func randomPIN() string {
	number, err := rand.Int(rand.Reader, big.NewInt(100000000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%08d", number.Int64())
}

func normalizePlaybackSettings(s *settings) {
	if s.PlayerPIN == "" {
		s.PlayerPIN = randomPIN()
	}
	if s.StreamLimit == 0 {
		s.StreamLimit = 1
	}
}

var pinFormat = regexp.MustCompile(`^[0-9]{6,12}$`)

func readJSON(path string, dest any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return decodeJSON(file, dest, maxState)
}

func decodeJSON(r io.Reader, dest any, limit int64) error {
	limited := &io.LimitedReader{R: r, N: limit + 1}
	d := json.NewDecoder(limited)
	if err := d.Decode(dest); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF || limited.N == 0 {
		return errors.New("neplatná nebo příliš velká data JSON")
	}
	return nil
}

func atomicWrite(path string, write func(io.Writer) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (a *app) saveState(next state) error {
	if err := atomicWrite(filepath.Join(a.dir, "state.json"), func(w io.Writer) error {
		return json.NewEncoder(w).Encode(next)
	}); err != nil {
		return err
	}
	a.state = next
	return nil
}

func (a *app) snapshot() state {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state
}

func validateSettings(s *settings) error {
	s.Seznam.defaults()
	if err := s.PlaylistCalendar.validate(); err != nil {
		return err
	}
	if err := s.GuideCalendar.validate(); err != nil {
		return err
	}
	if err := s.Seznam.validate(); err != nil {
		return err
	}
	s.PlaylistURL = strings.TrimSpace(s.PlaylistURL)
	if s.PlaylistURL != "" {
		if _, err := httpURL(s.PlaylistURL); err != nil || len(s.PlaylistURL) > 8192 {
			return errors.New("URL playlistu musí být platná adresa HTTP nebo HTTPS")
		}
	}
	if s.RefreshHours < 0 || s.RefreshHours > 168 || s.guideInterval() < 0 || s.guideInterval() > 168 || s.BackupKeep < 1 || s.BackupKeep > 30 || len(s.Guides) > 12 {
		return errors.New("zkontrolujte interval obnovy, počet záloh a počet zdrojů EPG")
	}
	if s.StreamLimit < 0 || s.StreamLimit > 16 || (s.PlayerPIN != "" && !pinFormat.MatchString(s.PlayerPIN)) {
		return errors.New("PIN musí mít 6 až 12 číslic a limit přehrávání musí být od 1 do 16")
	}
	if err := validateFFmpegOptions(*s); err != nil {
		return err
	}
	if s.StreamHeight != -1 && s.StreamHeight != 0 && s.StreamHeight != 720 && s.StreamHeight != 480 {
		return errors.New("zvolte původní kvalitu, FFmpeg bez zmenšení, 720p nebo 480p")
	}
	seen := map[string]bool{}
	for index := range s.Guides {
		g := &s.Guides[index]
		g.Name, g.URL = strings.TrimSpace(g.Name), strings.TrimSpace(g.URL)
		if _, err := httpURL(g.URL); err != nil || g.Name == "" || len(g.Name) > 150 || len(g.URL) > 8192 {
			return errors.New("každý zdroj EPG potřebuje název a platnou adresu HTTP nebo HTTPS")
		}
		if seen[g.URL] {
			return errors.New("zdroj EPG je v seznamu dvakrát")
		}
		seen[g.URL] = true
	}
	return nil
}

func (s settings) guideInterval() int {
	if s.GuideRefreshHours == nil {
		return s.RefreshHours
	}
	return *s.GuideRefreshHours
}

func (a *app) applySettings(s settings) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.state
	if s.PlayerPIN == "" {
		s.PlayerPIN = next.Settings.PlayerPIN
	}
	normalizePlaybackSettings(&s)
	if s.GuideRefreshHours == nil {
		s.GuideRefreshHours = next.Settings.GuideRefreshHours
	}
	s.Seznam.defaults()
	seznamChanged := next.Settings.Seznam != s.Seznam
	sourcesChanged := next.Settings.PlaylistURL != s.PlaylistURL || !slices.Equal(next.Settings.Guides, s.Guides) || seznamChanged
	if next.Settings.Seznam.Enabled != s.Seznam.Enabled || next.Settings.Seznam.Days != s.Seznam.Days || next.Settings.Seznam.APIKey != s.Seznam.APIKey {
		next.LastSeznamAttempt = time.Time{}
	}
	if next.Settings.PlaylistURL != s.PlaylistURL {
		if s.PlaylistURL == "" {
			next.Channels = nil
		}
		next.Playlist = sourceStatus{}
		next.PlaylistETag, next.PlaylistModified = "", ""
	}
	if next.Settings.RefreshHours == 0 && s.RefreshHours > 0 {
		next.LastAttempt = time.Now()
	}
	if next.Settings.guideInterval() == 0 && s.guideInterval() > 0 {
		next.LastGuideAttempt = time.Now()
	}
	next.Settings = s
	next.Guides = make(map[string]guideCache)
	for _, g := range s.allGuides() {
		if cached, found := a.state.Guides[sourceID(g)]; found {
			next.Guides[sourceID(g)] = cached
		}
	}
	if err := a.saveState(next); err != nil {
		return err
	}
	if sourcesChanged {
		a.generation++
	}
	return nil
}

func validateEdit(edit *channelEdit) error {
	edit.Name, edit.Group, edit.Logo = strings.TrimSpace(edit.Name), strings.TrimSpace(edit.Group), strings.TrimSpace(edit.Logo)
	edit.Note = strings.TrimSpace(edit.Note)
	if len(edit.backupIDs()) > 10 {
		return errInvalidBackup
	}
	if err := validateQuality(edit.Quality); err != nil {
		return err
	}
	for _, id := range edit.backupIDs() {
		if !channelID.MatchString(id) {
			return errInvalidBackup
		}
	}
	if len([]rune(edit.Note)) > 600 {
		return errors.New("komentář může mít nejvýše 600 znaků")
	}
	if len(edit.Name) > 300 || len(edit.Group) > 300 || len(edit.Logo) > 8192 || len(edit.EPG) > 4096 || edit.Order < 0 || edit.Order > 999999 || edit.Number < 0 || edit.Number > 999999 || edit.Position < 0 || edit.Position > 999999 || (edit.Backup != "" && !channelID.MatchString(edit.Backup)) {
		return errors.New("zkontrolujte délku polí a pořadí kanálu")
	}
	if edit.Logo != "" {
		if _, err := httpURL(edit.Logo); err != nil {
			return errors.New("logo musí mít platnou adresu HTTP nebo HTTPS")
		}
	}
	return nil
}

func (a *app) applyEdit(id string, edit channelEdit) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, item := range a.state.Channels {
		if item.ID == id {
			if edit.Backup == id {
				return errSelfBackup
			}
			next := a.state
			next.Edits = cloneEdits(next.Edits)
			if err := validateBackups(next, id, edit, next.Edits[id]); err != nil {
				return err
			}
			if edit == (channelEdit{}) {
				delete(next.Edits, id)
			} else {
				next.Edits[id] = edit
			}
			return a.saveState(next)
		}
	}
	return errChannelMissing
}

var errChannelMissing = errors.New("kanál už v playlistu není")
var errSelfBackup = errors.New("jako zálohu vyberte jiný kanál")
var errInvalidBackup = errors.New("vyberte dostupný záložní kanál s HTTP nebo HTTPS streamem")

func hideBackup(s state, id string) error {
	for _, ch := range s.Channels {
		if ch.ID == id && streamKind(ch.URL) != "" {
			edit := s.Edits[id]
			edit.Hidden = true
			s.Edits[id] = edit
			return nil
		}
	}
	return errInvalidBackup
}

func makeLineup(s state, includeHidden bool) []lineupChannel {
	index := indexGuides(s)
	entries := make([]lineupChannel, 0, len(s.Channels))
	for _, item := range s.Channels {
		edit := s.Edits[item.ID]
		match := index.match(item, edit)
		logo := ""
		if !edit.NoLogo {
			logo = firstValue(edit.Logo, item.Attrs["tvg-logo"], match.Icon)
		}
		entries = append(entries, lineupChannel{
			Channel: item, ID: item.ID, Kind: streamKind(item.URL), Name: firstValue(edit.Name, item.Name), Group: firstValue(edit.Group, item.Attrs["group-title"]),
			Logo: logo, Edit: edit, Match: match, StreamURL: item.URL,
			OriginalName: item.Name, OriginalGroup: item.Attrs["group-title"], OriginalLogo: item.Attrs["tvg-logo"],
			AudioOnly: strings.EqualFold(item.Attrs["radio"], "true") || item.Attrs["radio"] == "1" || strings.EqualFold(item.Attrs["tvg-type"], "radio"),
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i].Edit.Order, entries[j].Edit.Order
		return left > 0 && (right == 0 || left < right)
	})
	ordinal := 0
	for i := range entries {
		entries[i].Number = entries[i].Edit.Number
		if entries[i].Edit.New && entries[i].Number == 0 {
			continue
		}
		ordinal++
		if entries[i].Number == 0 {
			entries[i].Number = ordinal
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if left.Number != right.Number {
			return left.Number < right.Number
		}
		if left.Edit.Position != right.Edit.Position {
			return left.Edit.Position < right.Edit.Position
		}
		return left.Edit.Number > 0 && right.Edit.Number == 0
	})
	if !includeHidden {
		entries = slices.DeleteFunc(entries, func(ch lineupChannel) bool { return ch.Edit.Hidden })
	}
	return entries
}

func (a *app) setChannelNumber(id string, number int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.ContainsFunc(a.state.Channels, func(c channel) bool { return c.ID == id }) {
		return errChannelMissing
	}
	next := a.state
	next.Edits = cloneEdits(next.Edits)
	edit := next.Edits[id]
	edit.Number, edit.Position = number, 0
	if number > 0 {
		edit.New = false
	}
	next.Edits[id] = edit
	return a.saveState(next)
}

func cloneEdits(edits map[string]channelEdit) map[string]channelEdit {
	if edits == nil {
		return make(map[string]channelEdit)
	}
	return maps.Clone(edits)
}

var errNumberRange = errors.New("přečíslování by překročilo číslo 999 999")

func (a *app) renumberChannels(start int) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries := makeLineup(a.state, true)
	first := sort.Search(len(entries), func(i int) bool { return entries[i].Number >= start })
	count := len(entries) - first
	if count == 0 {
		return 0, nil
	}
	if count > 1000000-start {
		return 0, errNumberRange
	}
	next := a.state
	next.Edits = cloneEdits(next.Edits)
	for i, ch := range entries[first:] {
		edit := next.Edits[ch.ID]
		edit.Number, edit.Position = start+i, 0
		edit.New = false
		next.Edits[ch.ID] = edit
	}
	return count, a.saveState(next)
}

var errInvalidStreamURL = errors.New("výsledné adresy streamů musí být platné URL HTTP nebo HTTPS")
var errStreamRewrite = errors.New("zadejte dvě různé domény nebo dva různé začátky URL HTTP nebo HTTPS")
var streamDomain = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)

func (a *app) replaceStreamURLs(from, to string) (int, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	hostOnly := len(from) <= 253 && len(to) <= 253 && streamDomain.MatchString(from) && streamDomain.MatchString(to)
	if hostOnly {
		if strings.EqualFold(from, to) {
			return 0, errStreamRewrite
		}
	} else {
		_, fromErr := httpURL(from)
		_, toErr := httpURL(to)
		if fromErr != nil || toErr != nil || len(from) > 8192 || len(to) > 8192 || from == to {
			return 0, errStreamRewrite
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.state
	next.Channels = slices.Clone(next.Channels)
	count := 0
	for i, ch := range next.Channels {
		address := ""
		if hostOnly {
			u, err := httpURL(ch.URL)
			if err != nil || !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), from) {
				continue
			}
			port := u.Port()
			u.Host = to
			if port != "" {
				u.Host = net.JoinHostPort(to, port)
			}
			address = u.String()
		} else if tail, match := strings.CutPrefix(ch.URL, from); match {
			address = to + tail
		} else {
			continue
		}
		if _, err := httpURL(address); err != nil || len(address) > 8192 {
			return 0, errInvalidStreamURL
		}
		next.Channels[i].URL = address
		count++
	}
	if count == 0 {
		return 0, nil
	}
	if err := a.saveState(next); err != nil {
		return 0, err
	}
	a.generation++
	return count, nil
}

func (a *app) moveChannel(id, target string, after bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries := makeLineup(a.state, true)
	from := slices.IndexFunc(entries, func(ch lineupChannel) bool { return ch.ID == id })
	to := slices.IndexFunc(entries, func(ch lineupChannel) bool { return ch.ID == target })
	if from < 0 || to < 0 {
		return errChannelMissing
	}
	if from == to {
		return nil
	}
	if after {
		to++
	}
	if to > from {
		to--
	}
	if from == to {
		return nil
	}
	ids := make([]string, len(entries))
	for i, ch := range entries {
		ids[i] = ch.ID
	}
	ids = slices.Insert(slices.Delete(ids, from, from+1), to, id)
	first, last := min(from, to), max(from, to)
	for first > 0 && entries[first-1].Number == entries[first].Number {
		first--
	}
	for last+1 < len(entries) && entries[last+1].Number == entries[last].Number {
		last++
	}
	next := a.state
	next.Edits = cloneEdits(next.Edits)
	for i := first; i <= last; i++ {
		edit := next.Edits[ids[i]]
		edit.Number, edit.Position = entries[i].Number, i+1
		if edit.Number > 0 {
			edit.New = false
		}
		next.Edits[ids[i]] = edit
	}
	return a.saveState(next)
}

func (a *app) fetch(address, etag, modified string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("neplatná adresa zdroje")
	}
	req.Header.Set("User-Agent", "LadimTV/1.0")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if modified != "" {
		req.Header.Set("If-Modified-Since", modified)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, errors.New("zdroj je nedostupný nebo vypršel časový limit")
	}
	if (resp.StatusCode < 200 || resp.StatusCode >= 300) && (resp.StatusCode != 304 || (etag == "" && modified == "")) {
		resp.Body.Close()
		return nil, fmt.Errorf("zdroj odpověděl HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (a *app) refreshPlaylist(s *state) error {
	resp, err := a.fetch(s.Settings.PlaylistURL, s.PlaylistETag, s.PlaylistModified)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return nil
	}
	limited := &io.LimitedReader{R: resp.Body, N: maxPlaylist + 1}
	channels, err := parsePlaylist(limited, resp.Request.URL)
	if limited.N == 0 {
		return errors.New("playlist překročil limit 16 MiB")
	}
	if err != nil {
		return err
	}
	preserveChannelIDs(s.Channels, channels)
	if !reflect.DeepEqual(s.Channels, channels) {
		s.Channels = channels
	}
	s.PlaylistETag, s.PlaylistModified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	return nil
}

func (a *app) refreshGuide(source guideSource) (guideCache, error) {
	resp, err := a.fetch(source.URL, "", "")
	if err != nil {
		return guideCache{}, err
	}
	defer resp.Body.Close()
	input, closeInput, err := openGuideInput(resp.Body)
	if err != nil {
		return guideCache{}, errors.New("soubor XMLTV.gz se nepodařilo rozbalit")
	}
	defer closeInput()
	name := "guide-" + randomSecret() + ".xml.gz"
	var channels []guideChannel
	err = atomicWrite(filepath.Join(a.dir, "epg", name), func(w io.Writer) error {
		zipped, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		limit := &io.LimitedReader{R: input, N: maxGuide + 1}
		channels, err = scanGuide(io.TeeReader(limit, zipped), resp.Request.URL)
		closeErr := zipped.Close()
		if limit.N == 0 {
			return errors.New("rozbalený soubor XMLTV překročil limit 256 MiB")
		}
		if err != nil {
			return err
		}
		return closeErr
	})
	return guideCache{File: name, Channels: channels, sourceStatus: sourceStatus{Updated: time.Now()}}, err
}

var errRefreshRunning = errors.New("aktualizace už probíhá")
var errSourceMissing = errors.New("zdroj už není v nastavení")
var errSourcesChanged = errors.New("zdroje se během aktualizace změnily, spusťte ji znovu")

func (a *app) refresh() error {
	return a.refreshSource("")
}

func (a *app) refreshSource(id string) error {
	return a.refreshSourceTriggered(id, "Ruční")
}

func (a *app) refreshSourceTriggered(id, trigger string) error {
	if !a.job.TryLock() {
		return errRefreshRunning
	}
	defer a.job.Unlock()
	return a.refreshSourceLocked(id, trigger)
}

// The caller owns a.job throughout the refresh.
func (a *app) refreshSourceLocked(id, trigger string) (resultErr error) {
	defer a.cleanupGuides()
	a.mu.Lock()
	current, generation := a.state, a.generation
	if (id == "playlist" && current.Settings.PlaylistURL == "") ||
		(id != "" && id != "playlist" && id != "guides" && !slices.ContainsFunc(current.Settings.allGuides(), func(source guideSource) bool { return sourceID(source) == id })) {
		a.mu.Unlock()
		return errSourceMissing
	}
	playlist := id == "" || id == "playlist"
	allGuides := id == "" || id == "guides"
	seznam := current.Settings.Seznam.Enabled && (id == "" || id == seznamSourceID)
	var seznamResult guideCache
	var seznamErr error
	if seznam {
		started := time.Now()
		a.recordSeznam(trigger, "info", fmt.Sprintf("Spuštěna aktualizace: %d dní, všechny stanice z /broadcast.", current.Settings.Seznam.Days))
		a.seznamJobError.Store("")
		a.seznamRunning.Store(true)
		defer func() {
			if resultErr != nil && a.ctx.Err() == nil {
				a.seznamJobError.Store(resultErr.Error())
			}
			switch {
			case resultErr != nil:
				a.recordSeznam(trigger, "error", fmt.Sprintf("Aktualizace nedokončena: %v. Nová cache nebyla uložena.", resultErr))
			case seznamErr != nil:
				msg := "Předchozí cache zachována."
				if current.Guides[seznamSourceID].File == "" {
					msg = "Zatím není k dispozici žádná funkční cache."
				}
				a.recordSeznam(trigger, "error", fmt.Sprintf("Aktualizace selhala: %v. %s", seznamErr, msg))
			default:
				level := "success"
				if seznamResult.CoveredChannels < len(seznamResult.Channels) {
					level = "warning"
				}
				a.recordSeznam(trigger, level, fmt.Sprintf("Aktualizace úspěšná, cache uložena: %d pořadů, %d/%d stanic s programem (%d bez programu), poslední konec pořadu %s, trvání %s.", seznamResult.ProgrammeCount, seznamResult.CoveredChannels, len(seznamResult.Channels), len(seznamResult.Channels)-seznamResult.CoveredChannels, seznamResult.CoverageUntil.Local().Format("2.1.2006 15:04 MST"), time.Since(started).Round(time.Second)))
			}
			a.seznamRunning.Store(false)
		}()
	}
	var err error
	if playlist {
		current.LastAttempt = time.Now()
	}
	if allGuides {
		current.LastGuideAttempt = time.Now()
	}
	if playlist || allGuides {
		err = a.saveState(current)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}

	if playlist && current.Settings.PlaylistURL != "" {
		if err := a.refreshPlaylist(&current); err != nil {
			current.Playlist.Error = err.Error()
		} else {
			current.Playlist = sourceStatus{Updated: time.Now()}
		}
	}
	guides := make(map[string]guideCache, len(current.Settings.Guides))
	maps.Copy(guides, current.Guides)
	for _, source := range current.Settings.Guides {
		key := sourceID(source)
		if !allGuides && id != key {
			continue
		}
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		if cached, err := a.refreshGuide(source); err != nil {
			previous := current.Guides[key]
			previous.Error = err.Error()
			guides[key] = previous
		} else {
			guides[key] = cached
		}
	}

	if seznam {
		seznamResult, seznamErr = a.refreshSeznam(current.Settings.Seznam, trigger)
		if seznamErr != nil {
			previous := current.Guides[seznamSourceID]
			previous.Error = seznamErr.Error()
			guides[seznamSourceID] = previous
		} else {
			guides[seznamSourceID] = seznamResult
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if generation != a.generation {
		return errSourcesChanged
	}
	next := a.state
	if playlist && current.Playlist.Error == "" && len(next.Channels) > 0 {
		oldIDs := map[string]bool{}
		for _, ch := range next.Channels {
			oldIDs[ch.ID] = true
		}
		next.Edits = cloneEdits(next.Edits)
		for _, ch := range current.Channels {
			if !oldIDs[ch.ID] {
				if _, exists := next.Edits[ch.ID]; !exists {
					next.Edits[ch.ID] = channelEdit{Hidden: true, New: true}
				}
			}
		}
	}
	next.Channels, next.Playlist, next.Guides = current.Channels, current.Playlist, guides
	next.PlaylistETag, next.PlaylistModified = current.PlaylistETag, current.PlaylistModified
	if seznam {
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		// Persist completed attempts only, so an interrupted download is retried after restart.
		next.LastSeznamAttempt = time.Now()
	}
	return a.saveState(next)
}

var guideFilename = regexp.MustCompile(`^guide-[A-Za-z0-9_-]{43}\.xml\.gz$`)

func (a *app) cleanupGuides() {
	a.mu.Lock()
	defer a.mu.Unlock()
	keep := map[string]bool{}
	for _, cache := range a.state.Guides {
		keep[cache.File] = true
	}
	dir := filepath.Join(a.dir, "epg")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		name := entry.Name()
		if (guideFilename.MatchString(name) || strings.HasPrefix(name, ".tmp-")) && !keep[name] {
			os.Remove(filepath.Join(dir, name))
		}
	}
}

func (a *app) guideFiles(s state, channels []lineupChannel) []guideFile {
	bySource := map[string]map[string][]string{}
	for _, item := range channels {
		if item.Match.Key == "" {
			continue
		}
		sid, id, _ := strings.Cut(item.Match.Key, ":")
		if bySource[sid] == nil {
			bySource[sid] = map[string][]string{}
		}
		bySource[sid][id] = append(bySource[sid][id], item.ID)
	}
	var files []guideFile
	for _, source := range s.Settings.allGuides() {
		id := sourceID(source)
		name := s.Guides[id].File
		if len(bySource[id]) > 0 && guideFilename.MatchString(name) {
			if file, err := os.Open(filepath.Join(a.dir, "epg", name)); err == nil {
				files = append(files, guideFile{file, bySource[id]})
			}
		}
	}
	return files
}
