package audit

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxInlineText is the longest text an event carries itself. A longer one,
// such as a prompt or a response, goes to a file under steps/.
const maxInlineText = 8 * 1024

// payloadRef replaces a large text in an event's data. File is relative to
// the run folder.
type payloadRef struct {
	File  string `json:"file"`
	Bytes int    `json:"bytes"`
}

// payloadStore writes the large texts of one log's events.
type payloadStore struct {
	root string
	// written maps a text's hash to its file. The context in an event repeats
	// captured text that earlier events already stored.
	written map[[32]byte]string
}

// encode returns data as a JSON object, with each large text in a file.
func (s *payloadStore) encode(data map[string]any, path []string, seq int64) json.RawMessage {
	if len(data) == 0 {
		return json.RawMessage("{}")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		raw, _ = json.Marshal(map[string]string{"encoding_error": err.Error()})
		return raw
	}
	if len(raw) <= maxInlineText {
		return raw
	}
	// Work on the decoded JSON: the event's own data may hold structs, and
	// belongs to the caller.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		return raw
	}
	for key, value := range decoded {
		decoded[key] = s.externalize(value, path, seq, key)
	}
	small, err := json.Marshal(decoded)
	if err != nil {
		return raw
	}
	return small
}

func (s *payloadStore) externalize(value any, path []string, seq int64, name string) any {
	switch v := value.(type) {
	case string:
		if len(v) <= maxInlineText {
			return v
		}
		file, err := s.write(v, path, seq, name)
		if err != nil {
			return v // an event that is too long is better than one without its text
		}
		return payloadRef{File: file, Bytes: len(v)}
	case map[string]any:
		for key, item := range v {
			v[key] = s.externalize(item, path, seq, name+"-"+key)
		}
	case []any:
		for i, item := range v {
			v[i] = s.externalize(item, path, seq, fmt.Sprintf("%s-%d", name, i))
		}
	}
	return value
}

// write stores text in the step's folder and returns the file's path in the
// run folder. A link that leaves the run folder is not followed. The event is written after it, so it never names a missing file.
func (s *payloadStore) write(text string, path []string, seq int64, name string) (string, error) {
	hash := sha256.Sum256([]byte(text))
	if file, ok := s.written[hash]; ok {
		return file, nil
	}
	// The hash keeps apart two fields of one event whose names sanitize alike.
	file, err := writeStepFile(s.root, path, fmt.Sprintf("%d-%s-%x.txt", seq, SanitizeWorkflowName(name), hash[:4]), text)
	if err != nil {
		return "", err
	}
	s.written[hash] = file
	return file, nil
}

// stepOutput is the name of a built-in's JSON result in its step's folder.
const stepOutput = "output.json"

// WriteStepOutput writes a built-in's JSON result to output.json in the folder
// of the step that prefix names, under steps/ in the run folder runDir: the
// folder of the step's other files. prefix is from BuildPrefix, so no other
// step or loop iteration has the same folder. A later attempt of the step
// replaces the file.
func WriteStepOutput(runDir, prefix string, output any) error {
	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return err
	}
	_, err = writeStepFile(runDir, prefixPath(prefix), stepOutput, string(data)+"\n")
	return err
}

// writeStepFile writes text to the file name in the folder of the step at
// path, and returns the file's path in the run folder runDir. A link that
// leaves the run folder is not followed.
func writeStepFile(runDir string, path []string, name, text string) (string, error) {
	folder := "steps"
	for _, token := range path {
		folder = filepath.Join(folder, stepFolder(token))
	}
	root, err := os.OpenRoot(runDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(folder, 0o750); err != nil {
		return "", err
	}
	file := filepath.Join(folder, name)
	if err := writeFileAtomic(root, file, text); err != nil {
		return "", err
	}
	return file, nil
}

// maxFolderName is the longest file name, in bytes, that macOS and Linux
// file systems take.
const maxFolderName = 255

// stepFolder is the folder name of one token of a step's path. Different
// tokens have different names, also on a file system that ignores case: a ":"
// becomes ".", and any other byte that is not a-z, 0-9, "-" or "_" is
// percent-encoded. So iteration 0 of the loop l is l.0, never a step's l-0.
// A name that would be too long is its start, "%-" and the token's sha256: no
// encoding has a "%-", so it is never another token's name.
func stepFolder(token string) string {
	if token == "" {
		return "%" // not an encoding of any token
	}
	var name strings.Builder
	for _, b := range []byte(token) {
		switch {
		case b == ':':
			name.WriteByte('.')
		case 'a' <= b && b <= 'z', '0' <= b && b <= '9', b == '-', b == '_':
			name.WriteByte(b)
		default:
			fmt.Fprintf(&name, "%%%02x", b)
		}
	}
	if name.Len() > maxFolderName {
		return fmt.Sprintf("%s%%-%x", name.String()[:128], sha256.Sum256([]byte(token)))
	}
	return name.String()
}

func writeFileAtomic(root *os.Root, path, text string) error {
	tempPath := filepath.Join(filepath.Dir(path), ".payload-"+rand.Text())
	temp, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := temp.WriteString(text)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		_ = root.Remove(tempPath)
		return err
	}
	if err := root.Rename(tempPath, path); err != nil {
		_ = root.Remove(tempPath)
		return err
	}
	return nil
}

// Text returns a text field of an event's data, read from its file when the
// event only names one. A missing or different field is empty. runDir is the
// folder that holds the event log.
func (r *Record) Text(runDir, field string) (string, error) {
	ref, ok := r.Data[field].(map[string]any)
	if !ok {
		text, _ := r.Data[field].(string)
		return text, nil
	}
	file, _ := ref["file"].(string)
	text, err := readInFolder(runDir, file)
	if err != nil {
		return "", fmt.Errorf("event %d: read %s: %w", r.Seq, field, err)
	}
	return string(text), nil
}

// readInFolder reads a file of folder. It refuses a path or a link that leaves
// the folder.
func readInFolder(folder, file string) ([]byte, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(file)
}
