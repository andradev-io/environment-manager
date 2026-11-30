package pkgfile

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
)

// PublishError lists every reason a file cannot be published. It matches
// ErrInvalid.
type PublishError struct {
	Reasons []error
}

func (e *PublishError) Error() string {
	parts := make([]string, len(e.Reasons))
	for i, r := range e.Reasons {
		parts[i] = r.Error()
	}
	return "the file cannot be published: " + strings.Join(parts, "; ")
}

// Unwrap returns the reasons.
func (e *PublishError) Unwrap() []error { return append([]error(nil), e.Reasons...) }

// Is makes errors.Is(err, ErrInvalid) true.
func (e *PublishError) Is(target error) bool { return target == ErrInvalid }

// maxListedLines caps how many comment lines a reason lists.
const maxListedLines = 10

// CheckPublishable reports whether data may be published as a setup
// (section 4.4, publication rules): it must parse under the Public rules,
// have no origin key, no YAML comment anywhere, at most MaxBytesPublic
// bytes, MaxPublishGroups groups and MaxPublishItems items. The error is a
// *PublishError listing every reason found; when the file is not valid
// YAML, only the size and that error can be listed.
func CheckPublishable(data []byte) error {
	var reasons []error
	if len(data) > MaxBytes {
		return &PublishError{Reasons: []error{sizeReason(len(data))}}
	}
	if len(data) > MaxBytesPublic {
		reasons = append(reasons, sizeReason(len(data)))
	}
	doc, err := strictyaml.Parse(data, strictyaml.Options{MaxBytes: MaxBytes})
	if err != nil {
		return &PublishError{Reasons: append(reasons, err)}
	}
	if _, err := decode(doc, Public, false); err != nil {
		reasons = append(reasons, err)
	}
	root := doc.Root()
	if pr, ok := root.Lookup(keyOrigin); ok {
		reasons = append(reasons, pr.Key.Errorf("a published setup must not have an origin key (it marks a copy of someone else's setup)"))
	}
	if cs := doc.Comments(); len(cs) > 0 {
		reasons = append(reasons, commentReason(cs))
	}
	groups, items := counts(root)
	if groups > MaxPublishGroups {
		reasons = append(reasons, strictyaml.ErrorAt(0, "", "the file has %d groups; a published setup may have at most %d", groups, MaxPublishGroups))
	}
	if items > MaxPublishItems {
		reasons = append(reasons, strictyaml.ErrorAt(0, "", "the file has %d items; a published setup may have at most %d", items, MaxPublishItems))
	}
	if len(reasons) == 0 {
		return nil
	}
	return &PublishError{Reasons: reasons}
}

func sizeReason(n int) error {
	return strictyaml.ErrorAt(0, "", "the file is %d bytes; a published setup may have at most %d bytes", n, MaxBytesPublic)
}

func commentReason(cs []strictyaml.Comment) error {
	var lines []string
	last := 0
	for _, c := range cs {
		if c.Line == last {
			continue
		}
		last = c.Line
		lines = append(lines, strconv.Itoa(c.Line))
	}
	list := lines
	more := ""
	if len(list) > maxListedLines {
		list = list[:maxListedLines]
		more = fmt.Sprintf(" and %d more", len(lines)-maxListedLines)
	}
	word := "line"
	if len(lines) > 1 {
		word = "lines"
	}
	return strictyaml.ErrorAt(cs[0].Line, "", "a published setup may not have comments (free text that would be published); remove the comments on %s %s%s", word, strings.Join(list, ", "), more)
}

// counts returns the number of groups and items as written, whether or not
// the file is valid.
func counts(root *strictyaml.Node) (groups, items int) {
	g := root.Get(keyGroups)
	if g == nil {
		return 0, 0
	}
	for _, pr := range g.Pairs() {
		groups++
		items += len(pr.Value.Items())
	}
	return groups, items
}
