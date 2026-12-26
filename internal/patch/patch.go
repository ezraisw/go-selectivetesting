// Package patch reads unified diffs, and undoes them to get the old content of a file from its new one.
package patch

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// File is what a diff says about one file.
type File struct {
	Old, New string // Paths with slashes and without the prefix of git. "" if the file doesn't exist on that side.
	Binary   bool   // The diff doesn't have its content.
	Special  bool   // It is or was a symlink or submodule.

	hunks   []hunk
	removed *File // git writes a file that became something else, such as a symlink, as removed and added again.
}

// hunk is a piece of a file with changes. The numbers of lines start at 1. A side without lines names the line before.
type hunk struct {
	newStart, newCount int
	lines              []line
}

type line struct {
	kind byte   // ' ', '-' or '+'.
	text string // With its newline, unless the file ends without one.
}

var (
	hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
	submodule  = regexp.MustCompile(`^Submodule (.+) (?:[0-9a-f]{4,64}\.{2,3}[0-9a-f]{4,64}(?: \(.*\))?:?|contains (?:untracked|modified) content)$`)
)

const devNull = "/dev/null"

// Parse reads a unified diff, as git diff and diff -u write it. Text before the first file and between files is skipped,
// unless it can be about a change that the diff doesn't show. It is an error if there is text, but no file.
func Parse(diff []byte) ([]File, error) {
	if bytes.HasPrefix(diff, []byte("\xff\xfe")) {
		return nil, errors.New("the diff is in UTF-16. PowerShell does that, use git diff --output=<file> instead of >")
	}
	diff = bytes.TrimPrefix(diff, []byte("\xef\xbb\xbf")) // The byte order mark of UTF-8.
	if len(bytes.TrimSpace(diff)) == 0 {
		return nil, nil
	}
	p := parser{lines: strings.SplitAfter(string(diff), "\n")}
	if last := len(p.lines) - 1; p.lines[last] == "" {
		p.lines = p.lines[:last]
	}
	for p.next < len(p.lines) {
		if err := p.parseLine(); err != nil {
			return nil, err
		}
	}
	if p.ofFolders && !p.fromGit && p.text != nil {
		return nil, p.text
	}
	if len(p.files) == 0 {
		return nil, errors.New("there is no diff in the input")
	}
	return combine(p.files)
}

type parser struct {
	lines []string
	next  int // The index of the next line.

	files  []*File
	inGit  bool // The last file has a "diff --git" line, which already says what its paths are.
	ranged bool // The last file has its "---" and "+++" lines, so hunks can follow.

	// git describes every change, so any other line is only text. If diff compares folders, such a line names a file that
	// only one side has, or a binary one, in the language of the user.
	fromGit, ofFolders bool
	text               error // About the first of these lines.
}

// skip handles a line that is no part of a diff.
func (p *parser) skip(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	onlyOneSide := strings.HasPrefix(line, "Only in ")
	if p.text == nil || onlyOneSide && !p.ofFolders {
		p.text = p.errorf("%q doesn't show what changed. Use git diff, or diff with -N and LC_ALL=C", line)
	}
	p.ofFolders = p.ofFolders || onlyOneSide
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("line %d: %s", p.next, fmt.Sprintf(format, args...))
}

func (p *parser) parseLine() error {
	line := strings.TrimRight(p.lines[p.next], "\r\n")
	p.next++

	if rest, ok := strings.CutPrefix(line, "diff --git "); ok {
		name, ok := pathOfHeader(rest)
		p.files, p.inGit, p.ranged, p.fromGit = append(p.files, &File{Old: name, New: name}), true, false, true
		if !ok && !p.isRename() {
			return p.errorf("the paths in %q are unclear, use git diff without its own prefixes", line)
		}
		return nil
	}
	switch {
	case strings.HasPrefix(line, "\x1b["):
		return p.errorf("the diff has color codes, use git diff --no-color")
	case strings.HasPrefix(line, "diff --cc "), strings.HasPrefix(line, "diff --combined "), strings.HasPrefix(line, "@@@ "):
		return p.errorf("combined diffs are not supported, use git diff with one commit")
	case strings.HasPrefix(line, "--- ") && p.next < len(p.lines) && strings.HasPrefix(p.lines[p.next], "+++ "):
		return p.parsePaths(line)
	case strings.HasPrefix(line, "@@ ") && p.ranged:
		return p.parseHunk(line)
	}
	if match := submodule.FindStringSubmatch(line); match != nil {
		// From diff.submodule=log or diff. There can be more than one such line for a submodule.
		if !slices.ContainsFunc(p.files, func(f *File) bool { return f.Old == match[1] }) {
			p.files = append(p.files, &File{Old: match[1], New: match[1], Special: true})
		}
		p.inGit, p.ranged = false, false
		return nil
	}
	switch {
	case p.inGit && !p.ranged:
		p.parseDetail(line)
	case strings.HasPrefix(line, "diff "):
		p.ofFolders = true // The command that compared one of the files.
	default:
		if path := plainBinary(line); path != "" {
			p.files, p.ranged = append(p.files, &File{Old: path, New: path, Binary: true}), false
		} else {
			p.skip(line)
		}
	}
	return nil
}

// pathOfHeader returns the path in the names after "diff --git". Both are the same, apart from their prefix, unless the file
// is renamed or copied. Then it is said again further down.
func pathOfHeader(names string) (string, bool) {
	var old, current string
	if quoted, err := strconv.QuotedPrefix(names); err == nil {
		var err1, err2 error
		old, err1 = strconv.Unquote(quoted)
		current, err2 = strconv.Unquote(strings.TrimPrefix(names[len(quoted):], " "))
		if err1 != nil || err2 != nil {
			return "", false
		}
	} else {
		// There can be spaces in the name.
		middle := len(names) / 2
		if len(names)%2 == 0 || names[middle] != ' ' {
			return "", false
		}
		old, current = names[:middle], names[middle+1:]
	}
	if old == current {
		return old, true // From diff.noprefix.
	}
	const prefixes = "abciow12"
	isPrefixed := func(name string) bool {
		return len(name) > 2 && name[1] == '/' && strings.IndexByte(prefixes, name[0]) >= 0
	}
	if isPrefixed(old) && isPrefixed(current) && old[2:] == current[2:] {
		return old[2:], true
	}
	return "", false
}

// isRename reports whether the lines below a "diff --git" line say that the file is renamed or copied.
func (p *parser) isRename() bool {
	for _, line := range p.lines[p.next:min(p.next+5, len(p.lines))] {
		if strings.HasPrefix(line, "rename from ") || strings.HasPrefix(line, "copy from ") {
			return true
		}
	}
	return false
}

// parseDetail reads one of the lines between "diff --git" and the first hunk.
func (p *parser) parseDetail(line string) {
	f := p.files[len(p.files)-1]
	name, value, _ := cutLast(line)
	switch name {
	case "new file mode", "deleted file mode", "old mode", "new mode":
		f.Special = f.Special || isSpecial(value)
	}
	switch {
	case name == "new file mode":
		f.Old = ""
	case name == "deleted file mode":
		f.New = ""
	case strings.HasPrefix(line, "index "):
		f.Special = f.Special || isSpecial(value)
	case strings.HasPrefix(line, "rename from "):
		f.Old = unquote(strings.TrimPrefix(line, "rename from "))
	case strings.HasPrefix(line, "copy from "):
		f.Old = "" // The original stays, so this file is new.
	case strings.HasPrefix(line, "rename to "):
		f.New = unquote(strings.TrimPrefix(line, "rename to "))
	case strings.HasPrefix(line, "copy to "):
		f.New = unquote(strings.TrimPrefix(line, "copy to "))
	case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
		f.Binary = true
	}
}

func cutLast(line string) (before, after string, found bool) {
	i := strings.LastIndex(line, " ")
	if i < 0 {
		return line, "", false
	}
	return line[:i], line[i+1:], true
}

func isSpecial(mode string) bool { return mode == "120000" || mode == "160000" }

func unquote(name string) string {
	if path, err := strconv.Unquote(name); err == nil && strings.HasPrefix(name, `"`) {
		return path
	}
	return name
}

// parsePaths reads a "---" line and the "+++" line below it.
func (p *parser) parsePaths(line string) error {
	next := strings.TrimRight(p.lines[p.next], "\r\n")
	if p.inGit && !p.ranged {
		p.next++
		p.ranged = true
		return nil
	}
	// Without a header of git, there has to be a hunk. Otherwise this is ordinary text.
	if p.next+1 >= len(p.lines) || !strings.HasPrefix(p.lines[p.next+1], "@@ ") {
		return nil
	}
	p.next++
	p.files = append(p.files, plainFile(line[len("--- "):], next[len("+++ "):]))
	p.inGit, p.ranged = false, true
	return nil
}

// plainFile returns the file of a "---" and a "+++" line in a diff that is not from git. Both names are for the same file.
// The new one is where it is now. The old one can be in another folder, or have another ending, such as ".orig".
func plainFile(oldText, newText string) *File {
	oldName, isOld := plainName(oldText)
	newName, isNew := plainName(newText)
	if (oldName == devNull || strings.HasPrefix(oldName, "a/")) && (newName == devNull || strings.HasPrefix(newName, "b/")) {
		// Mercurial has the prefixes of git, but not its header.
		oldName, newName = strings.TrimPrefix(oldName, "a/"), strings.TrimPrefix(newName, "b/")
	}
	path := newName
	if path == devNull {
		path = oldName
	}
	var f File
	if isOld {
		f.Old = path
	}
	if isNew {
		f.New = path
	}
	return &f
}

// plainName returns the name in a "---" or "+++" line, and whether the file exists on that side. There can be a date behind
// it, which is the start of 1970 if it doesn't.
func plainName(text string) (string, bool) {
	name, date, _ := strings.Cut(text, "\t")
	missing := name == devNull || strings.HasPrefix(date, "1970-01-01 ") || strings.HasPrefix(date, "1969-12-31 ")
	return unquote(name), !missing
}

// plainBinary returns the path of the new file in a line such as "Binary files old/pic.png and new/pic.png differ", or "".
func plainBinary(line string) string {
	names, ok1 := strings.CutPrefix(line, "Binary files ")
	names, ok2 := strings.CutSuffix(names, " differ")
	if !ok1 || !ok2 {
		return ""
	}
	parts := strings.Split(names, " and ")
	for i := 1; i < len(parts); i++ {
		// The names can contain " and " too.
		oldName, newName := strings.Join(parts[:i], " and "), strings.Join(parts[i:], " and ")
		if path.Base(oldName) == path.Base(newName) {
			return newName
		}
	}
	return ""
}

func (p *parser) parseHunk(header string) error {
	match := hunkHeader.FindStringSubmatch(header)
	if match == nil {
		return p.errorf("%q is no valid hunk", header)
	}
	count := func(text string) int {
		if text == "" {
			return 1
		}
		n, _ := strconv.Atoi(text) // The pattern only allows digits. A number that is too long doesn't match any file.
		return n
	}
	h := hunk{newCount: count(match[3])}
	h.newStart, _ = strconv.Atoi(match[2])
	oldLeft, newLeft := count(match[1]), h.newCount

	withoutNewline := func() {
		if len(h.lines) > 0 {
			last := &h.lines[len(h.lines)-1]
			last.text = strings.TrimRight(last.text, "\r\n")
		}
	}
	for oldLeft > 0 || newLeft > 0 {
		if p.next >= len(p.lines) {
			p.next++
			return p.errorf("the diff ends in the middle of a hunk")
		}
		text := p.lines[p.next]
		p.next++
		kind := text[0]
		switch kind {
		case '\n', '\r': // With diff.suppressBlankEmpty.
			kind, text = ' ', " "+text
		case '\\': // "\ No newline at end of file" is about the line before.
			withoutNewline()
			continue
		}
		switch kind {
		case ' ':
			oldLeft, newLeft = oldLeft-1, newLeft-1
		case '-':
			oldLeft--
		case '+':
			newLeft--
		default:
			return p.errorf("%q doesn't belong into a hunk", strings.TrimRight(text, "\r\n"))
		}
		if oldLeft < 0 || newLeft < 0 {
			return p.errorf("the hunk has more lines than its header says")
		}
		h.lines = append(h.lines, line{kind, text[1:]})
	}
	if p.next < len(p.lines) && strings.HasPrefix(p.lines[p.next], "\\") {
		withoutNewline()
		p.next++
	}
	f := p.files[len(p.files)-1]
	f.hunks = append(f.hunks, h)
	return nil
}

// combine makes one file out of one that is removed and added again. If a path is there twice in any other way, its parts
// are for different versions of the file, so they can't be undone together.
func combine(parsed []*File) ([]File, error) {
	olds, news := make(map[string]*File), make(map[string]*File)
	add := func(files map[string]*File, path string, f *File) error {
		if path != "" && files[path] != nil {
			return fmt.Errorf(`the diff changes %s twice. Pass one diff, such as from "git diff", not a series of patches`, path)
		}
		files[path] = f
		return nil
	}
	for _, f := range parsed {
		if err := cmp.Or(add(olds, f.Old, f), add(news, f.New, f)); err != nil {
			return nil, err
		}
	}
	delete(olds, "")
	delete(news, "")

	var files []File
	for _, f := range parsed {
		if added := news[f.Old]; f.New == "" && added != nil && added.Old == "" {
			continue // It is part of the other one.
		}
		combined := *f
		if gone := olds[f.New]; f.Old == "" && gone != nil && gone.New == "" {
			combined.Old, combined.removed, combined.Special = f.New, gone, f.Special || gone.Special
		}
		files = append(files, combined)
	}
	return files, nil
}

// Undo returns the old content of a file, given its new one. For a deleted file, pass nil. The error names the first line
// that doesn't match.
func (f File) Undo(content []byte) ([]byte, error) {
	if f.Binary {
		return nil, errors.New("the diff doesn't have the content of this file")
	}
	if f.removed != nil {
		return f.removed.Undo(nil)
	}
	current := strings.SplitAfter(string(content), "\n")
	if last := len(current) - 1; current[last] == "" {
		current = current[:last]
	}

	var old strings.Builder
	write := func(text string) {
		// If the diff ignores spaces, a last line without a newline can be in front of others.
		if soFar := old.String(); soFar != "" && !hasNewline(soFar) {
			old.WriteByte('\n')
		}
		old.WriteString(text)
	}
	done := 0 // How many lines of the new content are handled.
	for _, h := range f.hunks {
		start := h.newStart - 1
		if h.newCount == 0 {
			start = h.newStart
		}
		if start < done {
			return nil, fmt.Errorf("the hunks of the diff overlap in line %d", h.newStart)
		}
		for ; done < min(start, len(current)); done++ {
			write(current[done])
		}
		for _, l := range h.lines {
			if l.kind == '-' {
				write(l.text)
				continue
			}
			number := start + 1
			start++
			if number > len(current) {
				return nil, fmt.Errorf("it has %d lines, but the diff has %q in line %d", len(current), trimEnd(l.text), number)
			}
			got := current[number-1]
			if trimEnd(got) != trimEnd(l.text) {
				return nil, fmt.Errorf("line %d is %q, but the diff has %q", number, trimEnd(got), trimEnd(l.text))
			}
			if hasNewline(got) != hasNewline(l.text) {
				return nil, fmt.Errorf("line %d is %q%s, but the diff has %q%s", number, trimEnd(got), newlineNote(got), trimEnd(l.text), newlineNote(l.text))
			}
			if l.kind == ' ' {
				write(got)
			}
			done++
		}
	}
	for ; done < len(current); done++ {
		write(current[done])
	}
	return []byte(old.String()), nil
}

// trimEnd removes the end of a line. With core.autocrlf, the diff and the file have different ones.
func trimEnd(text string) string {
	return strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
}

func hasNewline(text string) bool { return strings.HasSuffix(text, "\n") }

func newlineNote(text string) string {
	if hasNewline(text) {
		return ""
	}
	return " without a newline"
}
