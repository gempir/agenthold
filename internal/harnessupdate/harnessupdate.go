// Package harnessupdate manages the versions of the built-in harnesses.
//
// The harnesses layer of the guest image pins one version of each harness.
// This package lets the server run a newer one without a new image: it checks
// the harnesses' release channels (the npm registry, Antigravity's updater
// manifests), remembers the version new harness processes should run (the
// latest one when auto-update is on, otherwise the one an admin chose) and
// installs that version into a sandbox's home (~/.agenthold/harnesses) in the
// background. A harness keeps running the version it started with; the session
// manager restarts it once no turn uses it, so updates never interrupt work.
package harnessupdate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store/db"
)

const (
	// DefaultInterval is how often Run checks for new versions.
	DefaultInterval = 6 * time.Hour
	// DefaultNPMRegistry serves the npm harnesses' dist-tags.
	DefaultNPMRegistry = "https://registry.npmjs.org"
	// DefaultAgyManifests serves Antigravity CLI's updater manifests
	// (linux_arm64.json, linux_amd64.json).
	DefaultAgyManifests = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests"
)

// Store is the part of the store the service uses.
type Store interface {
	ListHarnessVersions(ctx context.Context) ([]db.HarnessVersion, error)
	GetHarnessVersion(ctx context.Context, harnessID string) (db.HarnessVersion, error)
	UpsertHarnessVersion(ctx context.Context, arg db.UpsertHarnessVersionParams) error
}

// Artifact is a native binary download of one architecture.
type Artifact struct {
	URL    string `json:"url"`
	SHA512 string `json:"sha512"`
}

// Release is one version of a harness and, for native binaries, its
// downloads by architecture ("arm64", "amd64").
type Release struct {
	Version   string              `json:"version"`
	Artifacts map[string]Artifact `json:"artifacts,omitempty"`
}

// State is what the UI shows about one harness.
type State struct {
	HarnessID string
	Name      string
	// Updatable: the harness has a release channel the service knows.
	Updatable bool
	// ImageVersion is the version in the harnesses layer.
	ImageVersion string
	// Version is the version new harness processes run: the selected one
	// when it is newer than the image's, the image's otherwise.
	Version string
	// FromImage: Version is the image's (nothing to install).
	FromImage bool
	// LatestVersion is the newest release seen by the last check.
	LatestVersion string
	AutoUpdate    bool
	CheckedAt     time.Time
	CheckError    string
}

// UpdateAvailable reports whether the latest release is newer than what runs.
func (s State) UpdateAvailable() bool {
	return s.LatestVersion != "" && Compare(s.LatestVersion, s.Version) > 0
}

// Service checks, selects and installs harness versions.
type Service struct {
	Store  Store
	Client *http.Client
	Log    *slog.Logger
	// Interval between automatic checks (DefaultInterval when 0).
	Interval time.Duration
	// NPMRegistry and AgyManifests override the release channels (tests).
	NPMRegistry  string
	AgyManifests string
	// OnChange is called after the version new processes of a harness run
	// changed (the session manager updates running harnesses).
	OnChange func(harnessID string)
	// SyncLayer, if set, builds/updates the shared read-only harness updates
	// layer whenever selected harness versions change so booting VMs share one
	// host page-cache copy instead of duplicating updates in every home.ext4.
	SyncLayer func(ctx context.Context, setupScript string)
	// Noter is told before and after a version is installed in a sandbox, whose
	// id is Install's key (nil: nobody wants to know).
	Noter sandbox.HarnessNoter
	// Pins overrides the image's versions (tests); nil reads the embedded pins.
	Pins map[string]string

	checkMu sync.Mutex
	pinOnce sync.Once
	pins    map[string]string

	// fileURLs accepts file:// downloads (tests).
	fileURLs bool

	mu         sync.Mutex
	installing map[string]chan struct{}
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

func (s *Service) client() *http.Client {
	if s.Client == nil {
		return &http.Client{Timeout: 30 * time.Second}
	}
	return s.Client
}

func (s *Service) imagePins() map[string]string {
	if s.Pins != nil {
		return s.Pins
	}
	s.pinOnce.Do(func() {
		var err error
		if s.pins, err = ImagePins(); err != nil {
			s.log().Warn("harness versions: cannot read the image's pins", "err", err)
		}
	})
	return s.pins
}

// ImageVersion is the version of harness ad in the harnesses layer.
func (s *Service) ImageVersion(ad *harness.Adapter) string {
	return s.imagePins()[ad.ID]
}

// managed lists the adapters the service manages: built-in harnesses of the
// image (an npm package or a native binary).
func managed() []*harness.Adapter {
	var out []*harness.Adapter
	for _, ad := range harness.List(false) {
		if ad.Package != "" || ad.Binary != "" {
			out = append(out, ad)
		}
	}
	return out
}

func managedAdapter(harnessID string) (*harness.Adapter, error) {
	ad, ok := harness.Get(harnessID)
	if !ok || ad.Hidden || (ad.Package == "" && ad.Binary == "") {
		return nil, fmt.Errorf("%w: %q", ErrUnknown, harnessID)
	}
	return ad, nil
}

// ErrUnknown is returned for a harness that does not exist or is not managed.
var ErrUnknown = errors.New("not a built-in harness")

// ErrNoRelease is returned when nothing is known about the latest release yet.
var ErrNoRelease = errors.New("no release found")

// updatable reports whether ad has a release channel.
func updatable(ad *harness.Adapter) bool {
	return ad.Package != "" || ad.Binary == agyBinary
}

// row loads the saved state of a harness (defaults when none: auto-update on).
func (s *Service) row(ctx context.Context, harnessID string) (db.HarnessVersion, error) {
	r, err := s.Store.GetHarnessVersion(ctx, harnessID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.HarnessVersion{HarnessID: harnessID, AutoUpdate: 1, ArtifactsJson: "{}", LatestJson: "{}"}, nil
	}
	return r, err
}

func (s *Service) save(ctx context.Context, r db.HarnessVersion) error {
	r.UpdatedAt = time.Now().Unix()
	return s.Store.UpsertHarnessVersion(ctx, db.UpsertHarnessVersionParams(r))
}

func (s *Service) state(ad *harness.Adapter, r db.HarnessVersion) State {
	st := State{
		HarnessID: ad.ID, Name: ad.Name, Updatable: updatable(ad), ImageVersion: s.ImageVersion(ad),
		LatestVersion: r.LatestVersion, AutoUpdate: r.AutoUpdate != 0, CheckError: r.CheckError,
	}
	if r.CheckedAt > 0 {
		st.CheckedAt = time.Unix(r.CheckedAt, 0)
	}
	st.Version, st.FromImage = st.ImageVersion, true
	if st.Updatable && r.Version != "" && Compare(r.Version, st.ImageVersion) > 0 {
		st.Version, st.FromImage = r.Version, false
	}
	return st
}

// List returns the state of every managed harness.
func (s *Service) List(ctx context.Context) ([]State, error) {
	rows, err := s.Store.ListHarnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]db.HarnessVersion{}
	for _, r := range rows {
		byID[r.HarnessID] = r
	}
	var out []State
	for _, ad := range managed() {
		r, ok := byID[ad.ID]
		if !ok {
			r = db.HarnessVersion{HarnessID: ad.ID, AutoUpdate: 1}
		}
		out = append(out, s.state(ad, r))
	}
	return out, nil
}

// Get returns the state of one managed harness.
func (s *Service) Get(ctx context.Context, harnessID string) (State, error) {
	ad, err := managedAdapter(harnessID)
	if err != nil {
		return State{}, err
	}
	r, err := s.row(ctx, harnessID)
	if err != nil {
		return State{}, err
	}
	return s.state(ad, r), nil
}

// target is the release new processes of ad run, or nil for the image's
// (imageVersion: the version the sandbox's layer carries). It is the selected
// version, but never older than this server's own pin of the image: a
// sandbox whose layer is behind the pin (it kept running across an upgrade, or
// its node is) gets the pinned version from the registry, which keeps the
// layer's version from being the version the server ships with.
func (s *Service) target(ctx context.Context, ad *harness.Adapter, imageVersion string) (*Release, error) {
	if !updatable(ad) {
		return nil, nil
	}
	r, err := s.row(ctx, ad.ID)
	if err != nil {
		return nil, err
	}
	rel := &Release{Version: r.Version}
	if r.Version != "" {
		_ = json.Unmarshal([]byte(r.ArtifactsJson), &rel.Artifacts)
	}
	// Only npm harnesses can be fetched by version alone (a native binary
	// needs the download of its release channel).
	if pin := s.ImageVersion(ad); ad.Package != "" && pin != "" && (rel.Version == "" || Compare(pin, rel.Version) > 0) {
		rel = &Release{Version: pin}
	}
	if rel.Version == "" || Compare(rel.Version, imageVersion) <= 0 {
		return nil, nil
	}
	return rel, nil
}

// Check asks the release channels for the latest versions (one harness, or
// all when harnessID is empty) and, where auto-update is on, selects them.
func (s *Service) Check(ctx context.Context, harnessID string) error {
	ads := managed()
	if harnessID != "" {
		ad, err := managedAdapter(harnessID)
		if err != nil {
			return err
		}
		ads = []*harness.Adapter{ad}
	}
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	var errs []error
	for _, ad := range ads {
		if !updatable(ad) {
			continue
		}
		if err := s.check(ctx, ad); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ad.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) check(ctx context.Context, ad *harness.Adapter) error {
	rel, ferr := s.latest(ctx, ad)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r, err := s.row(ctx, ad.ID)
	if err != nil {
		return err
	}
	r.CheckedAt = time.Now().Unix()
	r.CheckError = ""
	if ferr != nil {
		r.CheckError = ferr.Error()
	} else {
		raw, _ := json.Marshal(rel.Artifacts)
		r.LatestVersion, r.LatestJson = rel.Version, string(raw)
	}
	changed := false
	if ferr == nil && r.AutoUpdate != 0 {
		changed = s.selectLatest(ad, &r)
	}
	if err := s.save(ctx, r); err != nil {
		return err
	}
	if changed {
		s.log().Info("harness versions: auto-update selected a new version", "harness", ad.ID, "version", r.Version)
		s.changed(ad.ID)
	}
	return ferr
}

// selectLatest selects the latest release when it is newer than what runs;
// it reports whether the running version changes.
func (s *Service) selectLatest(ad *harness.Adapter, r *db.HarnessVersion) bool {
	before := s.state(ad, *r).Version
	if r.LatestVersion == "" || Compare(r.LatestVersion, before) <= 0 {
		return false
	}
	r.Version, r.ArtifactsJson = r.LatestVersion, r.LatestJson
	return s.state(ad, *r).Version != before
}

func (s *Service) changed(harnessID string) {
	if s.OnChange != nil {
		s.OnChange(harnessID)
	}
	if s.SyncLayer != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			script, err := s.BuildSharedLayerScript(ctx)
			if err != nil {
				s.log().Warn("harness versions: build shared layer script", "err", err)
				return
			}
			if script != "" {
				s.SyncLayer(ctx, script)
			}
		}()
	}
}

// Update checks for the latest release of a harness and selects it.
func (s *Service) Update(ctx context.Context, harnessID string) (State, error) {
	ad, err := managedAdapter(harnessID)
	if err != nil {
		return State{}, err
	}
	if !updatable(ad) {
		return State{}, fmt.Errorf("%s updates with agenthold releases", ad.Name)
	}
	if err := s.Check(ctx, harnessID); err != nil {
		return State{}, err
	}
	s.checkMu.Lock()
	r, err := s.row(ctx, harnessID)
	if err != nil {
		s.checkMu.Unlock()
		return State{}, err
	}
	if r.LatestVersion == "" {
		s.checkMu.Unlock()
		return State{}, ErrNoRelease
	}
	changed := s.selectLatest(ad, &r)
	if err := s.save(ctx, r); err != nil {
		s.checkMu.Unlock()
		return State{}, err
	}
	s.checkMu.Unlock()
	if changed {
		s.changed(harnessID)
	}
	return s.state(ad, r), nil
}

// SetAutoUpdate turns auto-update on or off. Turning it on selects the
// latest release already known (if newer).
func (s *Service) SetAutoUpdate(ctx context.Context, harnessID string, on bool) (State, error) {
	ad, err := managedAdapter(harnessID)
	if err != nil {
		return State{}, err
	}
	s.checkMu.Lock()
	r, err := s.row(ctx, harnessID)
	if err != nil {
		s.checkMu.Unlock()
		return State{}, err
	}
	r.AutoUpdate = 0
	changed := false
	if on {
		r.AutoUpdate = 1
		changed = s.selectLatest(ad, &r)
	}
	err = s.save(ctx, r)
	s.checkMu.Unlock()
	if err != nil {
		return State{}, err
	}
	if changed {
		s.changed(harnessID)
	}
	return s.state(ad, r), nil
}

// UseImage goes back to the image's version and turns auto-update off (it
// would select the latest release again).
func (s *Service) UseImage(ctx context.Context, harnessID string) (State, error) {
	ad, err := managedAdapter(harnessID)
	if err != nil {
		return State{}, err
	}
	s.checkMu.Lock()
	r, err := s.row(ctx, harnessID)
	if err != nil {
		s.checkMu.Unlock()
		return State{}, err
	}
	before := s.state(ad, r).Version
	r.AutoUpdate, r.Version, r.ArtifactsJson = 0, "", "{}"
	err = s.save(ctx, r)
	s.checkMu.Unlock()
	if err != nil {
		return State{}, err
	}
	st := s.state(ad, r)
	if st.Version != before {
		s.changed(harnessID)
	}
	return st, nil
}

// Run checks for new versions shortly after start and then every Interval.
func (s *Service) Run(ctx context.Context) {
	every := s.Interval
	if every <= 0 {
		every = DefaultInterval
	}
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := s.Check(ctx, ""); err != nil && ctx.Err() == nil {
			s.log().Warn("harness versions: check failed", "err", err)
		}
		t.Reset(every)
	}
}
