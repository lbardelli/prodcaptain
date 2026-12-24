package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/runs"
)

// MaxTextFile is the largest file a long value is read from (#189): a feature
// overview is pages, not a book, and the value then travels as one argument
// of `prodcaptain run`. The extension's router takes a prefilled value of the
// same size (MAX_VALUE in vscode/src/router.ts).
const MaxTextFile = 128 * 1024

// textFile is a long value read from a file: the file's name, never its
// path, and its text.
type textFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// readTextFile reads the Markdown or plain text file at path for a long
// value, such as feature-intake's goal (#189). A file that is not a regular
// file, can't be read, is empty, holds a NUL byte or is not UTF-8 (a binary
// file, such as a PDF or a Word file), or is larger than MaxTextFile is
// refused, with what to do instead. The file is only read. The text is kept
// as it is, its line breaks included; only a UTF-8 byte order mark is
// dropped.
func readTextFile(path string) (textFile, error) {
	name := filepath.Base(path)
	refuse := func(why string) error {
		return &Error{Kind: KindInvalidInput, Message: fmt.Sprintf("the file %s %s", name, why),
			Next: "choose a Markdown or plain text file of at most 128 KiB, or type the text"}
	}
	// cantRead says why, without the path an *fs.PathError would name.
	cantRead := func(err error) error {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return refuse("can't be read: " + err.Error())
	}
	// Anything but a regular file is refused before it is opened: opening a
	// named pipe would wait for a writer.
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return textFile{}, refuse("does not exist")
	case err != nil:
		return textFile{}, cantRead(err)
	case !info.Mode().IsRegular():
		return textFile{}, refuse("is not a file")
	}
	f, err := os.Open(path)
	if err != nil {
		return textFile{}, cantRead(err)
	}
	defer f.Close()
	info, err = f.Stat()
	switch {
	case err != nil:
		return textFile{}, cantRead(err)
	case !info.Mode().IsRegular():
		return textFile{}, refuse("is not a file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxTextFile+1))
	switch {
	case err != nil:
		return textFile{}, cantRead(err)
	case len(data) > MaxTextFile:
		return textFile{}, refuse("is larger than 128 KiB")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	switch {
	case bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data):
		return textFile{}, refuse("is not text: it may be a binary file, such as a PDF or a Word file")
	case strings.TrimSpace(string(data)) == "":
		return textFile{}, refuse("is empty")
	}
	return textFile{Name: name, Text: string(data)}, nil
}

// textFileCommand runs `prodcaptain text-file [--json] [--] <path>`: the file's
// name and text, as Start a run loads them into a long value's box (#189).
// It changes nothing.
func (a *app) textFileCommand(args []string) (any, error) {
	var words []string
	for i := 0; i < len(args); i++ {
		switch s := args[i]; {
		case s == "--":
			words = append(words, args[i+1:]...)
			i = len(args)
		case s == "--json":
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "text-file does not take %s\nusage: prodcaptain text-file [--json] [--] <path>", s)
		default:
			words = append(words, s)
		}
	}
	if len(words) != 1 || words[0] == "" {
		return nil, errf(KindInvalidInput, "text-file takes one path\nusage: prodcaptain text-file [--json] [--] <path>")
	}
	t, err := readTextFile(a.path(words[0]))
	if err != nil {
		return nil, err
	}
	a.text("%s", t.Text)
	return t, nil
}

// fileSuffix ends the name of a long value's file parameter: goal-file=<path>
// gives goal the file's text.
const fileSuffix = "-file"

// readParamFiles gives each long parameter the workflow declares that is
// named with fileSuffix in params, such as goal-file=<path>, the text of
// that file (#189). The run
// keeps the text, so a later change to the file changes nothing, and keeps
// the file's name, never its path, under the same parameter. A value given
// both ways is refused, and so is more than one of feature-intake's sources.
func (a *app) readParamFiles(workflow string, declared []model.Param, params map[string]string) error {
	if workflow == featureIntake {
		var given []string
		for _, n := range []string{"goal", "goal" + fileSuffix, "issue"} {
			if strings.TrimSpace(params[n]) != "" {
				given = append(given, n)
			}
		}
		if len(given) > 1 {
			return errf(KindInvalidInput, "feature-intake starts from one of goal, goal%s and issue, and was given %s: give only one of them", fileSuffix, strings.Join(given, " and "))
		}
	}
	for _, p := range declared {
		file, ok := params[p.Name+fileSuffix]
		if !p.Long || !ok {
			continue
		}
		if strings.TrimSpace(params[p.Name]) != "" {
			return errf(KindInvalidInput, "%s was given both as %s and as %s%s: give only one of them", p.Name, p.Name, p.Name, fileSuffix)
		}
		if strings.TrimSpace(file) == "" {
			return errf(KindInvalidInput, "%s%s needs the path of a Markdown or plain text file", p.Name, fileSuffix)
		}
		t, err := readTextFile(a.path(file))
		if err != nil {
			return err
		}
		params[p.Name], params[p.Name+fileSuffix] = t.Text, t.Name
	}
	return nil
}

// formatText is the format of a long value's field (#189).
const formatText = "text"

// readFiles is readParamFiles for the workflow name, as content ships it,
// reading that workflow alone. A workflow it can't read is left to run
// start, which refuses it with its own message.
func (a *app) readFiles(name string, params map[string]string) error {
	declared, err := runs.Params(a.env.content, name)
	if err != nil {
		return nil
	}
	return a.readParamFiles(name, declared, params)
}
