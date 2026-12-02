package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RepoInventoryOptions configura a inspeção determinística somente leitura de um repositório Git.
type RepoInventoryOptions struct {
	RepoDir          string
	IncludeKeyHashes bool // calcula SHA-256 para arquivos estruturais (.yyp, .md)
	IncludeFileList  bool // inclui lista completa de arquivos rastreados no JSON
	AllowNonGit      bool // permite inventário somente leitura por walk quando .git ainda não existe
}

// TrackedFileEntry descreve um arquivo rastreado pelo Git sem executar nenhum código.
type TrackedFileEntry struct {
	Path      string `json:"path"`
	Extension string `json:"extension"`
	TopDir    string `json:"top_dir"`
	Category  string `json:"category"`
	SizeBytes int64  `json:"size_bytes"`
	IsText    bool   `json:"is_text"`
	IsSymlink bool   `json:"is_symlink,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// GameMakerSummary agrega metadados estruturais observados em repositórios GameMaker (.yyp).
type GameMakerSummary struct {
	ProjectFiles []string `json:"project_files,omitempty"`
	ObjectNames  []string `json:"object_names,omitempty"`
	ScriptNames  []string `json:"script_names,omitempty"`
	RoomNames    []string `json:"room_names,omitempty"`
	SpriteNames  []string `json:"sprite_names,omitempty"`
	SoundNames   []string `json:"sound_names,omitempty"`
	ShaderNames  []string `json:"shader_names,omitempty"`
	GMLFileCount int      `json:"gml_file_count"`
	YYFileCount  int      `json:"yy_file_count"`
}

// RepoInventory representa o inventário determinístico completo de um repositório Git.
type RepoInventory struct {
	ToolID            string             `json:"tool_id"`
	IsGitRepo         bool               `json:"is_git_repo"`
	CanonicalPath     string             `json:"canonical_path,omitempty"`
	GitRoot           string             `json:"git_root"`
	Branch            string             `json:"branch"`
	BaselineCommit    string             `json:"baseline_commit"`
	WorkingTreeClean  bool               `json:"working_tree_clean"`
	DirtyEntriesCount int                `json:"dirty_entries_count"`
	TotalTrackedFiles int                `json:"total_tracked_files"`
	TotalBytes        int64              `json:"total_bytes"`
	TextFiles         int                `json:"text_files"`
	BinaryFiles       int                `json:"binary_files"`
	SymlinkFiles      int                `json:"symlink_files,omitempty"`
	ByCategory        map[string]int     `json:"by_category"`
	ByExtension       map[string]int     `json:"by_extension"`
	ByTopDir          map[string]int     `json:"by_top_dir"`
	ExistingDocs      []string           `json:"existing_docs,omitempty"`
	KeyFileHashes     map[string]string  `json:"key_file_hashes,omitempty"`
	GameMaker         *GameMakerSummary  `json:"gamemaker,omitempty"`
	Files             []TrackedFileEntry `json:"files,omitempty"`
	Duration          time.Duration      `json:"duration"`
	InspectedAt       time.Time          `json:"inspected_at"`
}

// InspectGitRepository executa uma inspeção determinística, somente leitura e confinada à raiz Git.
// Nunca modifica o repositório, nunca lê fora da raiz Git e nunca executa código do projeto alvo.
func InspectGitRepository(ctx context.Context, opts RepoInventoryOptions) (RepoInventory, error) {
	start := time.Now()
	if strings.TrimSpace(opts.RepoDir) == "" {
		return RepoInventory{}, errors.New("repo_dir is required")
	}
	absInput, err := filepath.Abs(strings.TrimSpace(opts.RepoDir))
	if err != nil {
		return RepoInventory{}, fmt.Errorf("resolve repo_dir: %w", err)
	}

	rootOut, err := runGitReadOnly(ctx, absInput, "rev-parse", "--show-toplevel")
	isGit := err == nil
	var (
		gitRoot    string
		branch     string
		baseCommit string
		dirtyCount int
		paths      []string
	)
	if isGit {
		gitRoot = filepath.Clean(strings.TrimSpace(rootOut))
		branchOut, err := runGitReadOnly(ctx, gitRoot, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return RepoInventory{}, fmt.Errorf("resolve branch: %w", err)
		}
		commitOut, err := runGitReadOnly(ctx, gitRoot, "rev-parse", "HEAD")
		if err != nil {
			return RepoInventory{}, fmt.Errorf("resolve HEAD: %w", err)
		}
		statusOut, err := runGitReadOnly(ctx, gitRoot, "status", "--porcelain")
		if err != nil {
			return RepoInventory{}, fmt.Errorf("check git status: %w", err)
		}
		lsOut, err := runGitReadOnlyBytes(ctx, gitRoot, "ls-files", "-z")
		if err != nil {
			return RepoInventory{}, fmt.Errorf("list tracked files: %w", err)
		}
		branch = strings.TrimSpace(branchOut)
		baseCommit = strings.TrimSpace(commitOut)
		for _, line := range strings.Split(strings.TrimRight(statusOut, "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				dirtyCount++
			}
		}
		for _, raw := range bytes.Split(lsOut, []byte{0}) {
			if len(raw) == 0 {
				continue
			}
			paths = append(paths, filepath.ToSlash(string(raw)))
		}
	} else {
		if !opts.AllowNonGit {
			return RepoInventory{}, fmt.Errorf("not a valid git repository: %w", err)
		}
		fi, statErr := os.Stat(absInput)
		if statErr != nil || !fi.IsDir() {
			return RepoInventory{}, fmt.Errorf("invalid directory %q: %v", absInput, statErr)
		}
		gitRoot = filepath.Clean(absInput)
		branch = "none"
		baseCommit = "none"
		walkErr := filepath.WalkDir(gitRoot, func(path string, d os.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, rErr := filepath.Rel(gitRoot, path)
			if rErr != nil {
				return nil
			}
			paths = append(paths, filepath.ToSlash(rel))
			return nil
		})
		if walkErr != nil {
			return RepoInventory{}, fmt.Errorf("walk directory: %w", walkErr)
		}
	}

	canonicalPath := gitRoot
	if realP, rErr := filepath.EvalSymlinks(gitRoot); rErr == nil {
		canonicalPath = filepath.Clean(realP)
	}

	inv := RepoInventory{
		ToolID:            "git.repo.inventory",
		IsGitRepo:         isGit,
		CanonicalPath:     canonicalPath,
		GitRoot:           gitRoot,
		Branch:            branch,
		BaselineCommit:    baseCommit,
		WorkingTreeClean:  isGit && dirtyCount == 0,
		DirtyEntriesCount: dirtyCount,
		ByCategory:        make(map[string]int),
		ByExtension:       make(map[string]int),
		ByTopDir:          make(map[string]int),
		InspectedAt:       time.Now().UTC(),
	}
	if opts.IncludeKeyHashes {
		inv.KeyFileHashes = make(map[string]string)
	}
	sort.Strings(paths)

	gm := &GameMakerSummary{}
	objSet := make(map[string]struct{})
	scrSet := make(map[string]struct{})
	rmSet := make(map[string]struct{})
	sprSet := make(map[string]struct{})
	sndSet := make(map[string]struct{})
	shdSet := make(map[string]struct{})

	for _, rel := range paths {
		full := filepath.Clean(filepath.Join(gitRoot, filepath.FromSlash(rel)))
		if !isInsideGitRoot(gitRoot, full) {
			continue
		}
		fi, lErr := os.Lstat(full)
		if lErr != nil {
			continue
		}

		ext := strings.ToLower(filepath.Ext(rel))
		if ext == "" {
			ext = "(none)"
		}
		topDir := "."
		if idx := strings.IndexByte(rel, '/'); idx > 0 {
			topDir = rel[:idx]
		}
		cat := classifyRepoFile(rel, ext)

		entry := TrackedFileEntry{
			Path:      rel,
			Extension: ext,
			TopDir:    topDir,
			Category:  cat,
			SizeBytes: fi.Size(),
		}

		if fi.Mode()&os.ModeSymlink != 0 {
			entry.IsSymlink = true
			inv.SymlinkFiles++
			inv.BinaryFiles++
		} else if fi.Mode().IsRegular() {
			isTxt := detectTextFile(full)
			entry.IsText = isTxt
			if isTxt {
				inv.TextFiles++
			} else {
				inv.BinaryFiles++
			}
			if opts.IncludeKeyHashes && (ext == ".yyp" || ext == ".md") {
				if h, hErr := computeFileSHA256(full); hErr == nil {
					entry.SHA256 = h
					inv.KeyFileHashes[rel] = h
				}
			}
		}

		inv.TotalTrackedFiles++
		inv.TotalBytes += fi.Size()
		inv.ByCategory[cat]++
		inv.ByExtension[ext]++
		inv.ByTopDir[topDir]++

		if cat == "docs" {
			inv.ExistingDocs = append(inv.ExistingDocs, rel)
		}

		// Metadados GameMaker determinísticos.
		if ext == ".yyp" {
			gm.ProjectFiles = append(gm.ProjectFiles, rel)
		}
		if ext == ".gml" {
			gm.GMLFileCount++
		}
		if ext == ".yy" {
			gm.YYFileCount++
		}
		parts := strings.Split(rel, "/")
		if len(parts) >= 2 {
			switch parts[0] {
			case "objects":
				objSet[parts[1]] = struct{}{}
			case "scripts":
				scrSet[parts[1]] = struct{}{}
			case "rooms":
				rmSet[parts[1]] = struct{}{}
			case "sprites":
				sprSet[parts[1]] = struct{}{}
			case "sounds":
				sndSet[parts[1]] = struct{}{}
			case "shaders":
				shdSet[parts[1]] = struct{}{}
			}
		}

		if opts.IncludeFileList {
			inv.Files = append(inv.Files, entry)
		}
	}

	if len(gm.ProjectFiles) > 0 || gm.GMLFileCount > 0 {
		gm.ObjectNames = sortedKeys(objSet)
		gm.ScriptNames = sortedKeys(scrSet)
		gm.RoomNames = sortedKeys(rmSet)
		gm.SpriteNames = sortedKeys(sprSet)
		gm.SoundNames = sortedKeys(sndSet)
		gm.ShaderNames = sortedKeys(shdSet)
		inv.GameMaker = gm
	}

	inv.Duration = time.Since(start)
	return inv, nil
}

func classifyRepoFile(rel, ext string) string {
	switch ext {
	case ".gml":
		return "gml"
	case ".yyp", ".yy":
		return "gamemaker_meta"
	case ".md", ".txt", ".rst", ".adoc":
		return "docs"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg",
		".wav", ".ogg", ".mp3", ".flac", ".ttf", ".otf", ".woff", ".woff2":
		return "image_audio_binary"
	case ".json", ".toml", ".yaml", ".yml", ".ini", ".cfg", ".xml", ".env":
		return "config"
	case ".go", ".py", ".js", ".ts", ".c", ".h", ".cpp", ".hpp", ".java", ".rs", ".sh", ".sql", ".html", ".css", ".vsh", ".fsh":
		return "code"
	}
	base := strings.ToLower(filepath.Base(rel))
	if base == ".gitignore" || base == ".gitattributes" || base == ".editorconfig" || base == "makefile" {
		return "config"
	}
	return "other"
}

func detectTextFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [8192]byte
	n, err := f.Read(buf[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	if n == 0 {
		return true
	}
	ctrl := 0
	for _, b := range buf[:n] {
		if b == 0 {
			return false
		}
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			ctrl++
		}
	}
	return float64(ctrl)/float64(n) <= 0.10
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isInsideGitRoot(root, cand string) bool {
	rel, err := filepath.Rel(root, cand)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func runGitReadOnly(ctx context.Context, dir string, args ...string) (string, error) {
	b, err := runGitReadOnlyBytes(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func runGitReadOnlyBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
