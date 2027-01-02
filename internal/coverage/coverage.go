// Package coverage counts the resource types a set of Terraform root modules plans.
package coverage

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Row is one resource type: how many resource blocks declare it, and in which roots.
type Row struct {
	Count int
	Type  string
	Roots []string
}

// Skipped is a module source that was not followed because it is not a local path.
type Skipped struct {
	Dir    string
	Source string
}

type Result struct {
	Rows    []Row
	Skipped []Skipped
}

var (
	resourceRe = regexp.MustCompile(`^resource\s+"([a-z0-9_]+)"`)
	moduleRe   = regexp.MustCompile(`^module\s+"`)
	sourceRe   = regexp.MustCompile(`^\s*source\s*=\s*"([^"]+)"`)
)

// Scan counts the resource types CI plans for each root: the .tf files directly in the root,
// plus every local module reachable through `source = "./..."` / `"../..."`. A module reads
// only the .tf files in its own directory, so subdirectories no module calls are not counted.
// Non-local sources (git URLs, registry addresses) are not followed and come back in Skipped.
func Scan(roots []string) (Result, error) {
	counts := map[string]int{}
	typeRoots := map[string][]string{}
	var res Result
	skipped := map[Skipped]bool{}

	for _, root := range roots {
		name := strings.TrimSuffix(root, "/")
		seen := map[string]bool{}
		var walk func(dir string) error
		walk = func(dir string) error {
			dir = filepath.Clean(dir)
			if seen[dir] {
				return nil
			}
			seen[dir] = true
			entries, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".tf" {
					continue
				}
				types, sources, err := parseFile(filepath.Join(dir, e.Name()))
				if err != nil {
					return err
				}
				for _, t := range types {
					counts[t]++
					if !contains(typeRoots[t], name) {
						typeRoots[t] = append(typeRoots[t], name)
					}
				}
				for _, s := range sources {
					if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
						child := filepath.Join(dir, s)
						if st, err := os.Stat(child); err != nil || !st.IsDir() {
							continue
						}
						if err := walk(child); err != nil {
							return err
						}
						continue
					}
					k := Skipped{Dir: dir, Source: s}
					if !skipped[k] {
						skipped[k] = true
						res.Skipped = append(res.Skipped, k)
					}
				}
			}
			return nil
		}
		if err := walk(root); err != nil {
			return Result{}, err
		}
	}

	for t, n := range counts {
		res.Rows = append(res.Rows, Row{Count: n, Type: t, Roots: typeRoots[t]})
	}
	sort.Slice(res.Rows, func(i, j int) bool {
		if res.Rows[i].Count != res.Rows[j].Count {
			return res.Rows[i].Count > res.Rows[j].Count
		}
		return res.Rows[i].Type < res.Rows[j].Type
	})
	sort.Slice(res.Skipped, func(i, j int) bool {
		if res.Skipped[i].Dir != res.Skipped[j].Dir {
			return res.Skipped[i].Dir < res.Skipped[j].Dir
		}
		return res.Skipped[i].Source < res.Skipped[j].Source
	})
	return res, nil
}

// parseFile returns the resource types declared in a file and the `source` of each module
// block. Both patterns are line-anchored, so commented-out blocks are ignored, and only a
// `source` inside a module block counts: provisioners and object resources also have one, and
// following those would count types CI never plans.
func parseFile(path string) (types, sources []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	inModule := false
	for sc.Scan() {
		line := sc.Text()
		if m := resourceRe.FindStringSubmatch(line); m != nil {
			types = append(types, m[1])
		}
		if moduleRe.MatchString(line) {
			inModule = true
		}
		if strings.HasPrefix(line, "}") {
			inModule = false
		}
		if inModule {
			if m := sourceRe.FindStringSubmatch(line); m != nil {
				sources = append(sources, m[1])
			}
		}
	}
	return types, sources, sc.Err()
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
