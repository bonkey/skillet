package source

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bonkey/skillet/internal/catalog"
	"github.com/bonkey/skillet/internal/paths"
)

// Index caches what Discover found in each clone. It is rebuilt per source
// whenever the clone's HEAD or the source's path differs from the cached one.
type Index struct {
	Sources map[string]*SourceIndex `json:"sources"`
	// Foreign holds, by source, the clones whose origin is another
	// repository than the source's url, such as the clone of a source whose
	// name differs only in case on a case-insensitive file system. They are
	// not in Sources, so Lookup never finds their skills.
	Foreign map[string]ForeignClone `json:"-"`
	paths   paths.Paths
}

type SourceIndex struct {
	Head   string           `json:"head"`
	Path   string           `json:"path,omitempty"` // the source's path key when it was indexed
	URL    string           `json:"url,omitempty"`  // the source's url, once the clone's origin matched it
	Skills map[string]Skill `json:"skills"`
}

// ForeignClone is a clone of another repository than its source's url.
type ForeignClone struct {
	*SourceIndex
	Origin string // the URL the clone was made from
}

// Resolved is a catalog skill located on disk.
type Resolved struct {
	Skill
	Source string
	Dir    string // absolute skill folder inside the clone
}

// LoadIndex returns an index that matches the current clones of the
// catalog's sources, refreshing and saving the cache where needed. A clone
// counts once its origin is the repository of its source's url.
func LoadIndex(p paths.Paths, c *catalog.Catalog) (*Index, error) {
	idx := &Index{Sources: map[string]*SourceIndex{}, Foreign: map[string]ForeignClone{}, paths: p}
	if data, err := os.ReadFile(p.IndexFile()); err == nil {
		if json.Unmarshal(data, idx) != nil || idx.Sources == nil {
			idx.Sources = map[string]*SourceIndex{}
		}
	}
	dirty := false
	for name := range idx.Sources {
		if _, ok := c.Sources[name]; !ok {
			delete(idx.Sources, name)
			dirty = true
		}
	}
	for name, src := range c.Sources {
		dir := p.RepoDir(name)
		head, err := Head(dir)
		if err != nil {
			if _, ok := idx.Sources[name]; ok {
				delete(idx.Sources, name)
				dirty = true
			}
			continue
		}
		entry, ok := idx.Sources[name]
		if !ok || entry.Head != head || entry.Path != src.Path {
			skills, err := Discover(dir, src.Path)
			if err != nil {
				return nil, err
			}
			entry, dirty = &SourceIndex{Head: head, Path: src.Path, Skills: skills}, true
		}
		if entry.URL != src.URL {
			// The stored origin, as git_protocol may have written it.
			origin, err := git(dir, "config", "--get", "remote.origin.url")
			if err == nil && (SameRepo(origin, src.URL) || SameRepo(origin, CloneURL(src.URL, "ssh"))) {
				entry.URL, dirty = src.URL, true
			} else {
				idx.Foreign[name] = ForeignClone{entry, origin}
			}
		}
		idx.Sources[name] = entry
	}
	if dirty {
		if err := idx.save(); err != nil {
			return nil, err
		}
	}
	// The cache keeps what a foreign clone holds; lookups do not see it.
	for name := range idx.Foreign {
		delete(idx.Sources, name)
	}
	return idx, nil
}

func (idx *Index) save() error {
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	file := idx.paths.IndexFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o644)
}

// Lookup locates a catalog skill. It fails when the source is not cloned or
// its clone does not contain the skill.
func (idx *Index) Lookup(c *catalog.Catalog, skill string) (Resolved, bool) {
	name, ok := c.SourceOf(skill)
	if !ok {
		return Resolved{}, false
	}
	src, ok := idx.Sources[name]
	if !ok {
		return Resolved{}, false
	}
	found, ok := src.Skills[skill]
	if !ok {
		return Resolved{}, false
	}
	dir := filepath.Join(idx.paths.RepoDir(name), filepath.FromSlash(found.Path))
	return Resolved{Skill: found, Source: name, Dir: dir}, true
}
