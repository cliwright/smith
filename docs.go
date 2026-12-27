// Package smith exposes the documentation and agent guide embedded in the
// smith binary. Keeping them embedded means `smith docs` always describes
// the version of smith that is running, with no network access or website
// skew.
package smith

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
)

// docsFS embeds only top-level markdown pages under docs/. Subdirectories
// such as adr/ and stylesheets/ are excluded: ADRs are design rationale on
// the web site, while docs serves operational pages.
//
//go:embed docs/*.md
var docsFS embed.FS

// DocPages returns the sorted list of available documentation page names
// without the .md suffix (for example "smith-yml", "reference").
func DocPages() []string {
	// The embedded tree is fixed at build time, so Glob cannot fail.
	entries, _ := fs.Glob(docsFS, "docs/*.md")
	pages := make([]string, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimPrefix(e, "docs/")
		pages = append(pages, strings.TrimSuffix(name, ".md"))
	}
	sort.Strings(pages)
	return pages
}

// Doc returns one embedded documentation page as raw markdown. page may be
// given with or without the .md suffix.
func Doc(page string) (string, error) {
	page = strings.TrimSuffix(page, ".md")
	if !slices.Contains(DocPages(), page) {
		return "", fmt.Errorf("unknown docs page %q (available: %s)", page, strings.Join(DocPages(), ", "))
	}
	data, err := docsFS.ReadFile("docs/" + page + ".md")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
