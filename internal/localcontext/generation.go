package localcontext

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type GenerationSource struct {
	Name     string
	Type     string
	Revision Revision
	Content  string
	Files    []string
	// InputMode is GenerationInputNormalized or GenerationInputRaw.
	InputMode string
	// CapturedBytes is the on-disk size of the files considered; TextBytes is
	// the size of the text actually sent to the generator.
	CapturedBytes int64
	TextBytes     int64
	Sessions      []string
}

// GenerationOptions controls which captured bytes are sent to a generator.
type GenerationOptions struct {
	// MaxTextBytes limits the text sent, measured after filtering and
	// normalization. Zero means no limit.
	MaxTextBytes int64
	// Raw sends captured files unchanged instead of normalized transcripts.
	Raw bool
	// Sessions limits harness files to the named session IDs.
	Sessions []string
}

// GenerationFileSize is one file's contribution to generation input.
type GenerationFileSize struct {
	Path  string
	Bytes int64
}

// GenerationLimitError reports input that is larger than the generation limit.
type GenerationLimitError struct {
	Context   string
	InputMode string
	TextBytes int64
	Limit     int64
	Largest   []GenerationFileSize
}

func (e *GenerationLimitError) Error() string {
	var message strings.Builder
	fmt.Fprintf(&message, "%s input for %s is %s (%d bytes), over the generation limit of %s (%d bytes)",
		e.InputMode, e.Context, FormatBytes(e.TextBytes), e.TextBytes, FormatBytes(e.Limit), e.Limit)
	if len(e.Largest) > 0 {
		message.WriteString("\nlargest files:")
		for _, file := range e.Largest {
			fmt.Fprintf(&message, "\n  %10s  %s", FormatBytes(file.Bytes), file.Path)
		}
	}
	return message.String()
}

// FormatBytes renders a byte count with a binary unit.
func FormatBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div, exp := int64(unit), 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(value)/float64(div), "KMGTPE"[exp])
}

// StateForGeneration returns a stable text view and revision while capture is
// locked. Binary files contribute to the revision but are not sent to the
// generator.
func (s *Store) StateForGeneration(name string, options GenerationOptions) (GenerationSource, error) {
	return s.contextForGeneration(name, options, map[string]bool{"state": true, "history": true}, []string{"harnesses"}, "memory generation requires state")
}

func (s *Store) ContextForKnowledge(name string, options GenerationOptions) (GenerationSource, error) {
	return s.contextForGeneration(name, options, map[string]bool{"state": true, "history": true, "memory": true}, []string{"harnesses", "memory"}, "knowledge generation requires state or memory")
}

func (s *Store) contextForGeneration(name string, options GenerationOptions, allowedTypes map[string]bool, roots []string, typeError string) (GenerationSource, error) {
	manifest, err := s.Get(name)
	if err != nil {
		return GenerationSource{}, err
	}
	if !allowedTypes[manifest.Type] {
		return GenerationSource{}, fmt.Errorf("source context %s is %s; %s", name, manifest.Type, typeError)
	}
	unlock, err := acquireCaptureLock(s.contextDir(name), 0)
	if err != nil {
		return GenerationSource{}, err
	}
	defer unlock()
	revision, err := s.revisionUnlocked(manifest)
	if err != nil {
		return GenerationSource{}, err
	}

	var paths []string
	contextRoot := s.contextDir(name)
	for _, rootName := range roots {
		root := filepath.Join(contextRoot, rootName)
		err = filepath.WalkDir(root, func(filePath string, item fs.DirEntry, walkErr error) error {
			if errors.Is(walkErr, os.ErrNotExist) && filePath == root {
				return fs.SkipDir
			}
			if walkErr != nil {
				return walkErr
			}
			if !item.IsDir() {
				paths = append(paths, filePath)
			}
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return GenerationSource{}, err
		}
	}
	sort.Strings(paths)
	mode := GenerationInputNormalized
	if options.Raw {
		mode = GenerationInputRaw
	}
	sessions := map[string]bool{}
	for _, session := range options.Sessions {
		sessions[session] = true
	}
	matchedSessions := map[string]bool{}
	var content bytes.Buffer
	var textBytes, capturedBytes int64
	var files []string
	var sizes []GenerationFileSize
	for _, filePath := range paths {
		info, err := os.Stat(filePath)
		if err != nil {
			return GenerationSource{}, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		relative, _ := filepath.Rel(contextRoot, filePath)
		relative = filepath.ToSlash(relative)
		if len(sessions) > 0 && strings.HasPrefix(relative, "harnesses/") {
			session := generationSessionID(relative)
			if !sessions[session] {
				continue
			}
			matchedSessions[session] = true
		}
		if !options.Raw && skipForNormalizedGeneration(relative) {
			continue
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return GenerationSource{}, err
		}
		if !utf8.Valid(data) {
			continue
		}
		capturedBytes += info.Size()
		if !options.Raw {
			data = normalizeForGeneration(relative, data)
		}
		textBytes += int64(len(data))
		sizes = append(sizes, GenerationFileSize{Path: relative, Bytes: int64(len(data))})
		files = append(files, relative)
		if options.MaxTextBytes > 0 && textBytes > options.MaxTextBytes {
			// Keep measuring so the error reports the full size, but stop
			// buffering text that will not be sent.
			continue
		}
		fmt.Fprintf(&content, "\n--- %s ---\n", relative)
		content.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			content.WriteByte('\n')
		}
	}
	for _, session := range options.Sessions {
		if !matchedSessions[session] {
			return GenerationSource{}, fmt.Errorf("session %s not found in %s", session, name)
		}
	}
	if options.MaxTextBytes > 0 && textBytes > options.MaxTextBytes {
		sort.SliceStable(sizes, func(i, j int) bool { return sizes[i].Bytes > sizes[j].Bytes })
		if len(sizes) > 5 {
			sizes = sizes[:5]
		}
		return GenerationSource{}, &GenerationLimitError{Context: name, InputMode: mode, TextBytes: textBytes, Limit: options.MaxTextBytes, Largest: sizes}
	}
	if content.Len() == 0 {
		return GenerationSource{}, errors.New("state context has no readable captured files")
	}
	var selected []string
	if len(options.Sessions) > 0 {
		selected = append(selected, options.Sessions...)
		sort.Strings(selected)
	}
	return GenerationSource{
		Name: name, Type: manifest.Type, Revision: revision, Content: content.String(), Files: files,
		InputMode: mode, CapturedBytes: capturedBytes, TextBytes: textBytes, Sessions: selected,
	}, nil
}

// generationSessionID returns the session a harness file belongs to. Claude
// stores harnesses/claude/project/ID.jsonl with subagent and tool-result files
// under harnesses/claude/project/ID/. Other harnesses store files under
// harnesses/HARNESS/sessions/, where the file name without its extension is
// the session ID, however deeply the file is nested.
func generationSessionID(relative string) string {
	parts := strings.Split(relative, "/")
	if len(parts) < 4 {
		return ""
	}
	if parts[2] == "sessions" {
		name := parts[len(parts)-1]
		return strings.TrimSuffix(name, path.Ext(name))
	}
	element := parts[3]
	if len(parts) == 4 {
		element = strings.TrimSuffix(element, path.Ext(element))
	}
	return element
}

func (s *Store) CreateDerivedMemory(name string, source GenerationSource, generator, memory string, transformationParameters ...map[string]string) (Manifest, error) {
	if err := validateName(name); err != nil {
		return Manifest{}, err
	}
	memory = strings.TrimSpace(memory)
	if memory == "" {
		return Manifest{}, errors.New("generator returned empty memory")
	}
	if strings.TrimSpace(generator) == "" {
		return Manifest{}, errors.New("generator identity is required")
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return Manifest{}, err
	}
	destination := s.contextDir(name)
	if _, err := os.Lstat(destination); err == nil {
		return Manifest{}, ErrAlreadyExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, err
	}
	staging, err := os.MkdirTemp(s.root, ".context-memory-")
	if err != nil {
		return Manifest{}, err
	}
	installed := false
	defer func() {
		if !installed {
			_ = os.RemoveAll(staging)
		}
	}()
	parameters := firstParameters(transformationParameters)
	manifest := Manifest{
		Version: manifestVersion, Name: name, Type: "memory", Backend: "filesystem",
		CreatedAt: s.now().UTC(), Captures: map[string]Capture{}, Attachments: map[string]Attachment{},
		Derivation: &Derivation{
			SourceContext: source.Name, SourceType: source.Type, SourceRevision: source.Revision.Digest,
			GeneratedAt: s.now().UTC(), Generator: generator, Parameters: parameters,
		},
	}
	if err := s.writeManifestAt(staging, manifest); err != nil {
		return Manifest{}, err
	}
	memoryDir := filepath.Join(staging, "memory")
	if err := os.MkdirAll(memoryDir, 0o700); err != nil {
		return Manifest{}, err
	}
	if err := os.WriteFile(filepath.Join(memoryDir, "MEMORY.md"), []byte(memory+"\n"), 0o600); err != nil {
		return Manifest{}, err
	}
	if err := os.Rename(staging, destination); err != nil {
		return Manifest{}, err
	}
	installed = true
	revision, err := s.PublishRevision(name, RevisionMetadata{
		Operation: "derive", Producer: generator, Parameters: parameters,
		Sources: []SourceReference{{Context: source.Name, Type: source.Type, Revision: source.Revision.Digest}},
	})
	if err != nil {
		return Manifest{}, err
	}
	manifest, err = s.Get(name)
	if err != nil {
		return Manifest{}, err
	}
	manifest.CurrentRevision = revision.ID
	return manifest, nil
}

func firstParameters(values []map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	return cloneStringMap(values[0])
}
