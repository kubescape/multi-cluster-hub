package frameworks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// ErrBundled refuses a change to a bundled framework.
var ErrBundled = errors.New("the framework is bundled with the hub and cannot change")

// InvalidError says what is wrong with a framework that a user gave.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

const (
	maxNameLength        = 100
	maxDescriptionLength = 1000
	maxControls          = 1000
	maxControlIDLength   = 64
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._ -]*[A-Za-z0-9])?$`)

// Service lists the bundled and the custom frameworks and changes the custom ones.
// A custom framework hides a bundled one of the same name, which a later regolibrary release may add.
type Service struct {
	store     hub.FrameworkStore
	catalogue catalogue
}

// New returns the service over the catalogue that hack/compliance-map writes, usually Regolibrary.
func New(store hub.FrameworkStore, regolibrary []byte) (*Service, error) {
	c, err := parseCatalogue(regolibrary)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, catalogue: c}, nil
}

// Version is the bundled regolibrary release, such as regolibrary/v2.0.39.
func (s *Service) Version() string { return s.catalogue.version }

// Controls returns the controls of the bundled release ordered by ID.
func (s *Service) Controls() []Control { return slices.Clone(s.catalogue.controls) }

// BundledControlIDs returns the controls of the bundled frameworks.
func (s *Service) BundledControlIDs() []string {
	var ids []string
	for _, framework := range s.catalogue.bundled {
		ids = append(ids, framework.ControlIDs...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// UnknownControls returns the controls of the framework that the bundled release does not have.
func (s *Service) UnknownControls(framework hub.Framework) []string {
	unknown := []string{}
	for _, id := range framework.ControlIDs {
		if !s.catalogue.known[id] {
			unknown = append(unknown, id)
		}
	}
	return unknown
}

// Frameworks returns the bundled and the custom frameworks ordered by name. The custom ones are read anew each time.
func (s *Service) Frameworks(ctx context.Context) ([]hub.Framework, error) {
	custom, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	frameworks := custom
	for _, bundled := range s.catalogue.bundled {
		if !slices.ContainsFunc(custom, func(framework hub.Framework) bool { return strings.EqualFold(framework.Name, bundled.Name) }) {
			bundled.ControlIDs = slices.Clone(bundled.ControlIDs)
			frameworks = append(frameworks, bundled)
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
	bundled, ok := s.catalogue.bundledFramework(name)
	if !ok {
		return hub.Framework{}, hub.ErrNotFound
	}
	bundled.ControlIDs = slices.Clone(bundled.ControlIDs)
	return bundled, nil
}

// Create makes a custom framework. A taken name, bundled or custom, in any case, is hub.ErrAlreadyExists.
func (s *Service) Create(ctx context.Context, name, description string, controlIDs []string) (hub.Framework, error) {
	framework, err := newFramework(name, description, controlIDs)
	if err != nil {
		return hub.Framework{}, err
	}
	if _, bundled := s.catalogue.bundledFramework(name); bundled {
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

// custom returns the custom framework of that name, ErrBundled for a bundled one, or hub.ErrNotFound.
func (s *Service) custom(ctx context.Context, name string) (hub.Framework, error) {
	framework, err := s.store.Get(ctx, name)
	if errors.Is(err, hub.ErrNotFound) {
		if _, bundled := s.catalogue.bundledFramework(name); bundled {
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
