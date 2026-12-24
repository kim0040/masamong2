package main

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"masamong/internal/docnames"
)

// programs are the files outside the pages that send a person to a section of a page: the texts of the
// programs, the install scripts and the line above every release's notes.
var programs = []string{"locales", ".github", "packaging", "install.sh", "install.ps1", "internal"}

var (
	heading    = regexp.MustCompile(`(?m)^ {0,3}#{1,6}[ \t]+(.+?)[ \t]*#*[ \t]*$`)
	namedPlace = regexp.MustCompile(`<a\s+(?:id|name)="([^"]+)"`)
	notInID    = regexp.MustCompile(`[^\p{L}\p{M}\p{Nd}\p{Pc}\- ]`)
	ourAddress = regexp.MustCompile(regexp.QuoteMeta(repoURL) + "[^\\s\"'`<>()\\\\]*#[^\\s\"'`<>()\\\\]+")
	repoInText = strings.NewReplacer("$repo/", "kim0040/masamong2/", "$REPO/", "kim0040/masamong2/")
)

// sections are the names (#…) that GitHub gives to the headings of a page.
func sections(text string) map[string]bool {
	text = docnames.WithoutCode(text)
	out, seen := map[string]bool{}, map[string]int{}
	for _, m := range heading.FindAllStringSubmatch(text, -1) {
		title := linkText.ReplaceAllString(image.ReplaceAllString(m[1], ""), "$1")
		id := strings.ReplaceAll(strings.ToLower(notInID.ReplaceAllString(title, "")), " ", "-")
		if n := seen[id]; n > 0 {
			out[fmt.Sprintf("%s-%d", id, n)] = true
		} else {
			out[id] = true
		}
		seen[id]++
	}
	for _, m := range namedPlace.FindAllStringSubmatch(text, -1) {
		out[strings.ToLower(m[1])] = true
	}
	return out
}

// checkSections reports links to a section (#…) that the page does not have: GitHub then opens the page at the top.
func checkSections(root string) []string {
	files, err := markdownFiles(root)
	if err != nil {
		return []string{"sections: " + err.Error()}
	}
	skip := gitIgnored(root, files)
	pages := map[string]map[string]bool{} // the sections of a page, nil where there is no such page
	of := func(page string) map[string]bool {
		if _, ok := pages[page]; !ok {
			pages[page] = nil
			if raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(page))); err == nil && strings.HasSuffix(page, ".md") {
				pages[page] = sections(string(raw))
			}
		}
		return pages[page]
	}
	var problems []string
	check := func(from, target string) {
		page, section, ok := strings.Cut(target, "#")
		if !ok || section == "" {
			return
		}
		want := from
		switch page {
		case "":
		case repoURL: // the page of the repository shows this one
			want = "README.md"
		default:
			if want, ok = linkTarget(from, page); !ok {
				return
			}
		}
		if name, err := url.PathUnescape(section); err == nil {
			section = name
		}
		if have := of(want); have != nil && !have[strings.ToLower(section)] {
			problems = append(problems, fmt.Sprintf("%s: %s has no section #%s", from, want, section))
		}
	}
	for _, f := range files {
		if skip[f] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			continue // checkLinks reports it
		}
		for _, target := range links(string(raw)) {
			check(f, target)
		}
	}
	for _, p := range programs {
		_ = filepath.WalkDir(filepath.Join(root, p), func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			switch filepath.Ext(file) {
			case ".json", ".yml", ".sh", ".ps1", ".go", ".ts", ".svelte", ".txt", ".cmd":
			default:
				return nil
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, file)
			for _, address := range ourAddress.FindAllString(repoInText.Replace(string(raw)), -1) {
				check(filepath.ToSlash(rel), address)
			}
			return nil
		})
	}
	return problems
}
