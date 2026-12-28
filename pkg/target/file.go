package target

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// LocalFile is a local JSON action target used for readback and undo without a remote system.
type LocalFile struct {
	N    string
	Path string
	mu   sync.Mutex
}

// FileConfig constructs a local file target.
type FileConfig struct {
	Name string
	Path string
}

type fileState struct {
	Values  map[string]any            `json:"values"`
	Applied map[string]map[string]any `json:"applied"`
	Prior   map[string]map[string]any `json:"prior"`
	Undone  map[string]bool           `json:"undone"`
}

// NewLocalFile returns a local JSON target. An empty path uses a temp file.
func NewLocalFile(cfg FileConfig) (*LocalFile, error) {
	if cfg.Name == "" {
		return nil, fmt.Errorf("file action target needs a name")
	}
	path := cfg.Path
	if path == "" {
		path = filepath.Join(os.TempDir(), "agent-factory-target-"+cfg.Name+".json")
	}
	f := &LocalFile{N: cfg.Name, Path: path}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := f.write(fileState{Values: map[string]any{}, Applied: map[string]map[string]any{}, Prior: map[string]map[string]any{}, Undone: map[string]bool{}}); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (f *LocalFile) Name() string { return f.N }

func (f *LocalFile) Capabilities() Capabilities {
	return Capabilities{RemembersKey: true, CanLookup: true, ConditionalOnFacts: true, LongestDelaySeconds: 0, SupportsUndo: true}
}

func (f *LocalFile) SupportsUndo() bool { return true }

func (f *LocalFile) ReadState() (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, err := f.read()
	if err != nil {
		return nil, err
	}
	return cloneMap(st.Values), nil
}

func (f *LocalFile) Send(key string, content, reliedOn map[string]any) SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, err := f.read()
	if err != nil {
		return SendResult{Proof: err.Error(), LostReply: true}
	}
	if _, ok := st.Applied[key]; ok {
		return SendResult{Applied: Bool(true), Proof: "repeat recognized; original effect kept"}
	}
	for fact, expected := range reliedOn {
		if fmt.Sprint(st.Values[fact]) != fmt.Sprint(expected) {
			return SendResult{Applied: Bool(false), Proof: "relied-on facts changed"}
		}
	}
	st.Prior[key] = cloneMap(st.Values)
	for k, v := range content {
		st.Values[k] = v
	}
	st.Applied[key] = cloneMap(content)
	if err := f.write(st); err != nil {
		return SendResult{Proof: err.Error(), LostReply: true}
	}
	return SendResult{Applied: Bool(true), Proof: "applied"}
}

func (f *LocalFile) Lookup(key string) *SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, err := f.read()
	if err != nil {
		return &SendResult{Proof: "not found yet"}
	}
	if _, ok := st.Applied[key]; ok {
		return &SendResult{Applied: Bool(true), Proof: "lookup found the change"}
	}
	return &SendResult{Proof: "not found"}
}

func (f *LocalFile) Remembers(key string) bool {
	found := f.Lookup(key)
	return found != nil && found.Applied != nil && *found.Applied
}

func (f *LocalFile) Verify(key string, expected map[string]any) Readback {
	state, err := f.ReadState()
	if err != nil {
		return Readback{State: "still_waiting", Err: err.Error(), Note: "target state cannot be read"}
	}
	if contentMatches(state, expected) {
		return Readback{State: "matched", Observed: state, Note: "readback matches the delivered change"}
	}
	found := f.Lookup(key)
	if found == nil || found.Applied == nil || !*found.Applied {
		return Readback{State: "still_waiting", Observed: state, Note: "delivered key is not visible yet"}
	}
	return Readback{State: "not_matched", Observed: state, Note: "readback differs from the delivered change"}
}

func (f *LocalFile) Undo(key string, content, prior map[string]any) SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, err := f.read()
	if err != nil {
		return SendResult{Proof: err.Error(), LostReply: true}
	}
	if st.Undone[key] {
		return SendResult{Applied: Bool(false), Proof: "already undone"}
	}
	touched := content
	if applied, ok := st.Applied[key]; ok && len(applied) > 0 {
		touched = applied
	}
	restore := prior
	if restore == nil {
		restore = st.Prior[key]
	}
	for k := range touched {
		if restore != nil {
			if v, ok := restore[k]; ok {
				st.Values[k] = v
				continue
			}
		}
		delete(st.Values, k)
	}
	delete(st.Applied, key)
	st.Undone[key] = true
	if err := f.write(st); err != nil {
		return SendResult{Proof: err.Error(), LostReply: true}
	}
	return SendResult{Applied: Bool(true), Proof: "reversed"}
}

func (f *LocalFile) read() (fileState, error) {
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		return fileState{}, err
	}
	var st fileState
	if err := json.Unmarshal(raw, &st); err != nil {
		return fileState{}, err
	}
	if st.Values == nil {
		st.Values = map[string]any{}
	}
	if st.Applied == nil {
		st.Applied = map[string]map[string]any{}
	}
	if st.Prior == nil {
		st.Prior = map[string]map[string]any{}
	}
	if st.Undone == nil {
		st.Undone = map[string]bool{}
	}
	return st, nil
}

func (f *LocalFile) write(st fileState) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".target-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, f.Path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
