package frameworks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// ErrBundled refuses a change to a framework of the regolibrary catalogue.
var ErrBundled = errors.New("the framework comes from the regolibrary catalogue and cannot change")

// ErrLoadingOff refuses a reload on a hub whose config turns run-time loading off.
var ErrLoadingOff = errors.New("loading the regolibrary catalogue at run time is off in the hub's config")

// InvalidError says what is wrong with a framework or a request that a user gave.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

// LoadError says why a catalogue could not be loaded. The catalogue in use stays.
type LoadError struct{ Err error }

func (e *LoadError) Error() string { return "cannot load the regolibrary catalogue: " + e.Err.Error() }

func (e *LoadError) Unwrap() error { return e.Err }

const (
	maxNameLength        = 100
	maxDescriptionLength = 1000
	maxControls          = 1000
	maxControlIDLength   = 64
	defaultCheckEvery    = 5 * time.Second
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._ -]*[A-Za-z0-9])?$`)
	releaseTag  = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
)

// Options turn loading the catalogue at run time on.
type Options struct {
	// Catalogues holds the catalogue that every hub process scores with.
	Catalogues hub.CatalogueStore
	// Load fetches the catalogue of the configured URL, or of the release tag version when it is not empty.
	Load func(ctx context.Context, version string) (hub.Catalogue, error)
	// TakesVersion tells whether the configured URL is that of a latest release, so that a reload may name another.
	TakesVersion bool
	// LatestURL is the configured URL when the config leaves it at its default, else empty.
	// A bundled catalogue of a newer release then wins over one loaded from that URL.
	LatestURL string
	// CheckEvery is how long a process scores with the catalogue it read before it looks at the store again.
	CheckEvery time.Duration
}

// Service lists the frameworks of the regolibrary catalogue and the custom ones, and changes the custom ones.
// A custom framework hides one of the catalogue of the same name, which a later regolibrary release may add.
type Service struct {
	store   hub.FrameworkStore
	bundled *Catalogue
	opts    Options

	mu      sync.Mutex
	current *Catalogue
	// seen is the stored generation that current was chosen from, or -1 before the first look.
	seen    int64
	checked time.Time
}

// New returns the service over the catalogue that hack/compliance-map writes, usually Regolibrary.
func New(store hub.FrameworkStore, regolibrary []byte) (*Service, error) {
	return NewLoading(store, regolibrary, Options{})
}

// NewLoading returns the service over regolibrary and the catalogue that opts load. Without opts.Catalogues
// it keeps regolibrary and loads nothing.
func NewLoading(store hub.FrameworkStore, regolibrary []byte, opts Options) (*Service, error) {
	bundled, err := parseCatalogue(regolibrary)
	if err != nil {
		return nil, err
	}
	bundled.Bundled = true
	if opts.CheckEvery == 0 {
		opts.CheckEvery = defaultCheckEvery
	}
	return &Service{store: store, bundled: bundled, opts: opts, current: bundled, seen: -1}, nil
}

// Loading tells whether the hub loads catalogues at run time.
func (s *Service) Loading() bool { return s.opts.Catalogues != nil }

// Bundled returns the catalogue bundled with the hub.
func (s *Service) Bundled() *Catalogue { return s.bundled }

// Catalogue returns the catalogue in use: the stored one, or the bundled one when there is none, when the
// stored one does not parse, or when it came from the default URL and the bundled one is of a newer release.
func (s *Service) Catalogue(ctx context.Context) (*Catalogue, error) {
	if !s.Loading() {
		return s.bundled, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen >= 0 && time.Since(s.checked) < s.opts.CheckEvery {
		return s.current, nil
	}
	generation, err := s.opts.Catalogues.Generation(ctx)
	if err != nil {
		return nil, err
	}
	s.checked = time.Now()
	if generation == s.seen {
		return s.current, nil
	}
	return s.readStored(ctx)
}

// readStored chooses the catalogue in use from the stored one. The caller holds mu.
func (s *Service) readStored(ctx context.Context) (*Catalogue, error) {
	stored, err := s.opts.Catalogues.Get(ctx)
	if errors.Is(err, hub.ErrNotFound) {
		s.use(s.bundled, 0)
		return s.current, nil
	}
	if err != nil {
		return nil, err
	}
	loaded, err := parseCatalogue(stored.Data)
	switch {
	case err != nil:
		logger.L().Warning("the stored regolibrary catalogue does not parse, so the hub uses the bundled one",
			helpers.String("url", stored.URL), helpers.Error(err))
		s.use(s.bundled, stored.Generation)
	case s.opts.LatestURL != "" && stored.URL == s.opts.LatestURL && loaded.olderThan(s.bundled):
		s.use(s.bundled, stored.Generation)
	default:
		loaded.URL, loaded.LoadedAt, loaded.Generation = stored.URL, stored.LoadedAt, stored.Generation
		s.use(loaded, stored.Generation)
	}
	return s.current, nil
}

func (s *Service) use(c *Catalogue, generation int64) {
	if s.current != c && (s.current.Version != c.Version || s.current.Generation != c.Generation || s.current.Bundled != c.Bundled) {
		logger.L().Info("regolibrary catalogue in use", helpers.String("version", c.Version),
			helpers.String("bundled", strconv.FormatBool(c.Bundled)), helpers.String("url", c.URL))
	}
	s.current, s.seen = c, generation
}

// Reload loads the catalogue of the configured URL, or of the release tag version, and stores it for every hub
// process. It returns the catalogue in use afterwards and whether the stored one changed. On a LoadError the
// catalogue in use stays.
func (s *Service) Reload(ctx context.Context, version string) (*Catalogue, bool, error) {
	if !s.Loading() {
		return nil, false, ErrLoadingOff
	}
	if version != "" {
		if !releaseTag.MatchString(version) {
			return nil, false, &InvalidError{"version: a release tag such as v2.0.39"}
		}
		if !s.opts.TakesVersion {
			return nil, false, &InvalidError{"version: the hub's catalogue URL names one release, so a reload cannot name another"}
		}
	}
	loaded, err := s.opts.Load(ctx, version)
	if err != nil {
		return nil, false, &LoadError{err}
	}
	if _, err := parseCatalogue(loaded.Data); err != nil {
		return nil, false, &LoadError{fmt.Errorf("%s: %w", loaded.URL, err)}
	}
	loaded.LoadedAt = time.Now().UTC()
	replaced, err := s.opts.Catalogues.Put(ctx, loaded)
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checked = time.Now()
	current, err := s.readStored(ctx)
	return current, replaced, err
}

// CatalogueControlIDs returns the controls of the frameworks of the catalogue in use.
func (s *Service) CatalogueControlIDs(ctx context.Context) ([]string, error) {
	c, err := s.Catalogue(ctx)
	if err != nil {
		return nil, err
	}
	return c.ControlIDs(), nil
}

// Frameworks returns the catalogue's and the custom frameworks ordered by name. The custom ones are read anew each time.
func (s *Service) Frameworks(ctx context.Context) ([]hub.Framework, error) {
	c, err := s.Catalogue(ctx)
	if err != nil {
		return nil, err
	}
	custom, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	frameworks := custom
	for _, regolibrary := range c.frameworks {
		if !slices.ContainsFunc(custom, func(framework hub.Framework) bool { return strings.EqualFold(framework.Name, regolibrary.Name) }) {
			regolibrary.ControlIDs = slices.Clone(regolibrary.ControlIDs)
			frameworks = append(frameworks, regolibrary)
		}
	}
	slices.SortFunc(frameworks, func(a, b hub.Framework) int { return strings.Compare(a.Name, b.Name) })
	return frameworks, nil
}

// Get returns the framework of that name in any case, or hub.ErrNotFound.
func (s *Service) Get(ctx context.Context, name string) (hub.Framework, error) {
	framework, err := s.store.Get(ctx, name)
	if !errors.Is(err, hub.ErrNotFound) {
		return framework, err
	}
	c, err := s.Catalogue(ctx)
	if err != nil {
		return hub.Framework{}, err
	}
	regolibrary, ok := c.framework(name)
	if !ok {
		return hub.Framework{}, hub.ErrNotFound
	}
	return regolibrary, nil
}

// Create makes a custom framework. A taken name, of the catalogue or custom, in any case, is hub.ErrAlreadyExists.
func (s *Service) Create(ctx context.Context, name, description string, controlIDs []string) (hub.Framework, error) {
	framework, err := newFramework(name, description, controlIDs)
	if err != nil {
		return hub.Framework{}, err
	}
	c, err := s.Catalogue(ctx)
	if err != nil {
		return hub.Framework{}, err
	}
	if _, taken := c.framework(name); taken {
		return hub.Framework{}, hub.ErrAlreadyExists
	}
	if err := s.store.Create(ctx, framework); err != nil {
		return hub.Framework{}, err
	}
	return framework, nil
}

// Import makes a custom framework from a Kubescape framework object, as regolibrary, the CLI, or the backend write it.
// It keeps the name, the description, and the control IDs, and drops the rest.
func (s *Service) Import(ctx context.Context, object []byte) (hub.Framework, error) {
	type control struct {
		ControlID *string `json:"controlID"`
	}
	var framework struct {
		Name           string    `json:"name"`
		Description    string    `json:"description"`
		ControlsIDs    []string  `json:"controlsIDs"`
		Controls       []control `json:"controls"`
		ActiveControls []control `json:"activeControls"`
	}
	if err := json.Unmarshal(object, &framework); err != nil {
		return hub.Framework{}, &InvalidError{"the body is not a Kubescape framework object: " + err.Error()}
	}
	controlIDs := framework.ControlsIDs
	for _, c := range slices.Concat(framework.Controls, framework.ActiveControls) {
		if c.ControlID == nil {
			return hub.Framework{}, &InvalidError{"controls: every control needs its controlID"}
		}
		controlIDs = append(controlIDs, *c.ControlID)
	}
	return s.Create(ctx, framework.Name, framework.Description, controlIDs)
}

// Replace changes the description and the controls of a custom framework.
func (s *Service) Replace(ctx context.Context, name, description string, controlIDs []string) (hub.Framework, error) {
	existing, err := s.custom(ctx, name)
	if err != nil {
		return hub.Framework{}, err
	}
	framework, err := newFramework(existing.Name, description, controlIDs)
	if err != nil {
		return hub.Framework{}, err
	}
	if err := s.store.Replace(ctx, framework); err != nil {
		return hub.Framework{}, err
	}
	return framework, nil
}

// Delete removes a custom framework.
func (s *Service) Delete(ctx context.Context, name string) error {
	if _, err := s.custom(ctx, name); err != nil {
		return err
	}
	return s.store.Delete(ctx, name)
}

// custom returns the custom framework of that name, ErrBundled for one of the catalogue, or hub.ErrNotFound.
func (s *Service) custom(ctx context.Context, name string) (hub.Framework, error) {
	framework, err := s.store.Get(ctx, name)
	if errors.Is(err, hub.ErrNotFound) {
		c, err := s.Catalogue(ctx)
		if err != nil {
			return hub.Framework{}, err
		}
		if _, regolibrary := c.framework(name); regolibrary {
			return hub.Framework{}, ErrBundled
		}
	}
	return framework, err
}

func newFramework(name, description string, controlIDs []string) (hub.Framework, error) {
	if len(name) > maxNameLength || !namePattern.MatchString(name) {
		return hub.Framework{}, &InvalidError{fmt.Sprintf(
			"name: use letters, digits, spaces, dots, dashes, and underscores, starting and ending with a letter or digit, at most %d characters",
			maxNameLength)}
	}
	if utf8.RuneCountInString(description) > maxDescriptionLength {
		return hub.Framework{}, &InvalidError{fmt.Sprintf("description: at most %d characters", maxDescriptionLength)}
	}
	ids, err := uniqueControlIDs(controlIDs)
	if err != nil {
		return hub.Framework{}, err
	}
	return hub.Framework{Name: name, Description: description, ControlIDs: ids, Custom: true}, nil
}

// uniqueControlIDs sorts the control IDs and drops duplicates.
func uniqueControlIDs(controlIDs []string) ([]string, error) {
	ids := slices.Clone(controlIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 || len(ids) > maxControls {
		return nil, &InvalidError{fmt.Sprintf("controls: give 1 to %d control IDs", maxControls)}
	}
	for _, id := range ids {
		if id == "" || utf8.RuneCountInString(id) > maxControlIDLength {
			return nil, &InvalidError{fmt.Sprintf("controls: a control ID has 1 to %d characters", maxControlIDLength)}
		}
	}
	return ids, nil
}
