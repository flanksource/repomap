package deps

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
)

func (f *FactSet) Pretty() api.Text {
	t := clicky.Text(filepath.Base(f.Root.Dir), "font-bold")
	if f.Root.Commit != "" {
		t = t.Append(fmt.Sprintf("  %.8s", f.Root.Commit), "text-muted")
	}
	if f.Root.Dirty {
		t = t.Append("  dirty", "text-yellow-600")
	} else {
		t = t.Append("  clean", "text-green-600")
	}
	t = t.NewLine().Append(f.Root.Dir, "text-muted")
	if f.Root.Remote != "" {
		t = t.NewLine().Append(f.Root.Remote, "text-muted")
	}
	byID := make(map[string]FactDependency, len(f.Dependencies))
	files := map[string][]FactDependency{}
	resources := map[string][]FactResource{}
	direct := 0
	for _, d := range f.Dependencies {
		byID[d.ID] = d
		if d.Direct {
			direct++
		}
		file := ""
		if d.Location != nil {
			file = d.Location.File
		}
		files[file] = append(files[file], d)
	}
	for _, r := range f.Resources {
		resources[r.Location.File] = append(resources[r.Location.File], r)
	}
	t = t.NewLine().Append(fmt.Sprintf("Manifests %d   Direct %d   Nodes %d   Edges %d   Resources %d",
		len(f.Manifests), direct, len(f.Dependencies), len(f.Edges), len(f.Resources)), "font-bold")
	t = t.Add(f.prettyFindings(byID))
	for _, m := range f.Manifests {
		t = t.NewLine().NewLine().Add(m.prettyManifest(files[m.Path], resources[m.Path], byID))
	}
	if len(files[""]) > 0 {
		t = t.NewLine().NewLine().Append("Graph nodes without declarations", "font-bold").Add(prettyFactDependencies(files[""]))
	}
	return t
}

func (m FactManifest) prettyManifest(deps []FactDependency, resources []FactResource, byID map[string]FactDependency) api.Textable {
	t := clicky.Text(m.Path, "font-bold").Append(fmt.Sprintf("  sha256 %.10s", m.SHA256), "text-muted")
	images := map[string]bool{}
	for _, r := range resources {
		t = t.Add(r.prettyResource(byID))
		for _, c := range r.Containers {
			for _, id := range c.Images {
				images[id] = true
			}
		}
	}
	return t.Add(prettyFactDependencies(slices.DeleteFunc(deps, func(d FactDependency) bool { return images[d.ID] })))
}

func prettyFactDependencies(deps []FactDependency) api.Textable {
	sort.SliceStable(deps, func(i, j int) bool {
		a, b := deps[i], deps[j]
		if a.Direct != b.Direct {
			return a.Direct
		}
		if a.Location != nil && b.Location != nil {
			return a.Location.StartLine < b.Location.StartLine
		}
		return a.Project < b.Project
	})
	width := 0
	for _, d := range deps {
		width = min(40, max(width, utf8.RuneCountInString(d.Name)))
	}
	t := api.Text{}
	for _, d := range deps {
		t = t.NewLine().Append("  ")
		if d.Location != nil {
			t = t.Add(d.Location.prettyPosition()).Append("  ")
		} else if d.Project != "" {
			t = t.Append(d.Project+"  ", "text-muted")
		}
		t = t.Append(string(d.Manager), managerStyle(d.Manager)).Space()
		if d.Version != "" {
			t = t.Append(fmt.Sprintf("%-*s  ", width, d.Name)).Append(d.Version, "text-green-600")
		} else {
			t = t.Append(d.Name)
		}
		if d.Dev && d.Scope != "devDependencies" {
			t = t.Append("  dev", "text-muted")
		}
		if d.Scope != "" && d.Scope != "direct" && d.Scope != "dependencies" && d.Scope != "require" {
			t = t.Append("  "+d.Scope, "text-muted")
		} else if d.Indirect && d.Location != nil {
			t = t.Append("  indirect", "text-muted")
		}
	}
	return t
}

func (l Location) prettyPosition() api.Textable {
	return clicky.Text(fmt.Sprintf("%4d:%-3d", l.StartLine, l.StartColumn), "text-muted")
}

func (r FactResource) prettyResource(byID map[string]FactDependency) api.Textable {
	t := api.Text{}.NewLine().Append("  ").Add(r.Location.prettyPosition()).Append("  ").Add(r.Ref.Pretty())
	for _, c := range r.Containers {
		t = t.NewLine().Append("  ").Add(c.Location.prettyPosition()).Append("    ").Append(c.Name, "font-bold")
		for _, id := range c.Images {
			d := byID[id]
			t = t.Append(" → ", "text-muted").Append(d.Name).Space().Append(d.Version, "text-green-600")
		}
	}
	return t
}

func (f *FactSet) prettyFindings(byID map[string]FactDependency) api.Textable {
	t := api.Text{}
	for _, w := range f.Warnings {
		t = t.NewLine().Append("Warning", "font-bold text-yellow-600")
		if w.Manager != "" {
			t = t.Space().Append(string(w.Manager), managerStyle(w.Manager))
		}
		if w.Project != "" && w.Project != f.Root.Dir {
			t = t.Space().Append(w.Project, "text-muted")
		}
		t = t.Append("  " + w.Message)
	}
	if len(f.SecurityUpdates) > 0 {
		t = t.NewLine().NewLine().Append(fmt.Sprintf("Security (%d)", len(f.SecurityUpdates)), "font-bold")
	}
	for _, s := range f.SecurityUpdates {
		t = t.NewLine().Append("  ")
		if s.Severity != "" {
			t = t.Append(strings.ToUpper(s.Severity)+"  ", "font-bold text-red-600")
		}
		t = t.Append(byID[s.DependencyID].Name, "font-bold").Space().Append(s.CurrentVersion)
		if s.TargetVersion != "" {
			t = t.Append(" → "+s.TargetVersion, "text-green-600")
		}
		t = t.Append(fmt.Sprintf("  %s:%d:%d", s.Location.File, s.Location.StartLine, s.Location.StartColumn), "text-muted")
		if s.Image != nil {
			t = t.NewLine().Append("    " + imageSecuritySummary(s.Image))
		}
		if s.Error != "" {
			t = t.NewLine().Append("    "+s.Error, "text-red-600")
		}
		if info := strings.TrimSpace(s.CVE + " " + s.GHSA + " " + s.Summary); info != "" {
			t = t.NewLine().Append("    " + info)
		}
		if s.URL != "" {
			t = t.NewLine().Append("    "+s.URL, "text-cyan-600")
		}
	}
	return t
}
