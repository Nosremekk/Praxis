package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// GameMakerObjectInfo descreve a hierarquia e eventos GML de um objeto GameMaker.
type GameMakerObjectInfo struct {
	Name       string   `json:"name"`
	YYPath     string   `json:"yy_path"`
	ParentName string   `json:"parent_name,omitempty"`
	Persistent bool     `json:"persistent,omitempty"`
	GMLEvents  []string `json:"gml_events,omitempty"`
}

// GameMakerMissingRef registra uma referência declarada em .yy/.yyp cujo arquivo físico não existe.
type GameMakerMissingRef struct {
	DeclaredIn string `json:"declared_in"`
	Field      string `json:"field"`
	TargetPath string `json:"target_path"`
}

// GameMakerInspection consolida a análise estática segura de um projeto GameMaker (sem compilar GML).
type GameMakerInspection struct {
	ProjectFile          string                `json:"project_file"`
	ResourceCounts       map[string]int        `json:"resource_counts"`
	VirtualFolderPaths   []string              `json:"virtual_folder_paths,omitempty"`
	AuthorialScripts     []string              `json:"authorial_scripts,omitempty"`
	ThirdPartyHints      []string              `json:"third_party_hints,omitempty"`
	Objects              []GameMakerObjectInfo `json:"objects,omitempty"`
	LegacyOldFiles       []string              `json:"legacy_old_files,omitempty"`
	MissingDeclaredFiles []GameMakerMissingRef `json:"missing_declared_files,omitempty"`
	MalformedMetadata    []string              `json:"malformed_metadata,omitempty"`
}

var gmTrailingCommaRe = regexp.MustCompile(`,(\s*[}\]])`)

// parseGameMakerJSON tolera vírgulas finais comuns em arquivos .yyp/.yy gerados pelo GameMaker IDE.
func parseGameMakerJSON(raw []byte, dst any) error {
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	cleaned = gmTrailingCommaRe.ReplaceAll(cleaned, []byte("$1"))
	return json.Unmarshal(cleaned, dst)
}

// InspectGameMakerProject realiza análise estática determinística e somente leitura de arquivos .yyp/.yy
// sem executar nem compilar GML, distinguindo pastas virtuais do IDE de arquivos físicos e detectando
// referências declaradas a arquivos ausentes.
func InspectGameMakerProject(ctx context.Context, repoDir string) (GameMakerInspection, error) {
	inv, err := InspectGitRepository(ctx, RepoInventoryOptions{
		RepoDir:         repoDir,
		IncludeFileList: true,
		AllowNonGit:     true,
	})
	if err != nil {
		return GameMakerInspection{}, err
	}
	tracked := make(map[string]bool, len(inv.Files))
	for _, f := range inv.Files {
		tracked[f.Path] = true
	}

	out := GameMakerInspection{
		ResourceCounts: make(map[string]int),
	}

	// Localiza o arquivo .yyp raiz.
	var yypRel string
	for _, f := range inv.Files {
		if f.TopDir == "." && strings.EqualFold(f.Extension, ".yyp") {
			yypRel = f.Path
			break
		}
	}
	if yypRel == "" {
		return out, fmt.Errorf("no root .yyp GameMaker project file found")
	}
	out.ProjectFile = yypRel

	// Lê e analisa o .yyp com limite seguro de 4 MiB.
	yypFull := filepath.Join(inv.GitRoot, filepath.FromSlash(yypRel))
	yypRaw, err := readRegularFileBounded(yypFull, 4*1024*1024)
	if err != nil {
		return out, fmt.Errorf("read %s: %w", yypRel, err)
	}
	var yypDoc struct {
		Folders []struct {
			Name       string `json:"name"`
			FolderPath string `json:"folderPath"`
		} `json:"Folders"`
		Resources []struct {
			ID struct {
				Name string `json:"name"`
				Path string `json:"path"`
			} `json:"id"`
		} `json:"resources"`
		IncludedFiles []struct {
			Name     string `json:"name"`
			FilePath string `json:"filePath"`
		} `json:"IncludedFiles"`
	}
	if err := parseGameMakerJSON(yypRaw, &yypDoc); err != nil {
		out.MalformedMetadata = append(out.MalformedMetadata, fmt.Sprintf("%s: %v", yypRel, err))
		return out, nil
	}

	for _, fl := range yypDoc.Folders {
		if strings.TrimSpace(fl.FolderPath) != "" {
			out.VirtualFolderPaths = append(out.VirtualFolderPaths, filepath.ToSlash(strings.TrimSpace(fl.FolderPath)))
		}
	}
	sort.Strings(out.VirtualFolderPaths)

	for _, r := range yypDoc.Resources {
		p := filepath.ToSlash(strings.TrimSpace(r.ID.Path))
		if p == "" {
			continue
		}
		top := "."
		if idx := strings.IndexByte(p, '/'); idx > 0 {
			top = p[:idx]
		}
		out.ResourceCounts[top]++
		if !tracked[p] {
			out.MissingDeclaredFiles = append(out.MissingDeclaredFiles, GameMakerMissingRef{
				DeclaredIn: yypRel,
				Field:      "resources.id.path",
				TargetPath: p,
			})
		}
		if top == "scripts" {
			if strings.HasPrefix(r.ID.Name, "scr_") {
				out.AuthorialScripts = append(out.AuthorialScripts, r.ID.Name)
			}
		}
	}
	sort.Strings(out.AuthorialScripts)

	// Identifica bibliotecas de terceiros sustentadas por arquivos de licença ou prefabs.
	thirdPartySet := make(map[string]struct{})
	for _, f := range inv.Files {
		lower := strings.ToLower(f.Path)
		if strings.Contains(lower, ".old.") {
			out.LegacyOldFiles = append(out.LegacyOldFiles, f.Path)
		}
		if strings.HasPrefix(lower, "datafiles/") && strings.Contains(lower, "license") {
			thirdPartySet[f.Path] = struct{}{}
		}
		if strings.HasPrefix(lower, "prefabs/") && strings.HasSuffix(lower, ".yyp") {
			thirdPartySet[f.Path] = struct{}{}
		}
	}
	out.ThirdPartyHints = sortedKeys(thirdPartySet)
	sort.Strings(out.LegacyOldFiles)

	// Mapeia eventos GML por objeto e analisa .yy de objetos e rooms (hierarquia + creationCodeFile).
	objEvents := make(map[string][]string)
	for _, f := range inv.Files {
		if strings.HasPrefix(f.Path, "objects/") && strings.EqualFold(f.Extension, ".gml") {
			parts := strings.Split(f.Path, "/")
			if len(parts) >= 3 {
				objEvents[parts[1]] = append(objEvents[parts[1]], f.Path)
			}
		}
	}

	for _, f := range inv.Files {
		if !strings.EqualFold(f.Extension, ".yy") || strings.Contains(strings.ToLower(f.Path), ".old.") {
			continue
		}
		if strings.HasPrefix(f.Path, "objects/") {
			raw, rErr := readRegularFileBounded(filepath.Join(inv.GitRoot, filepath.FromSlash(f.Path)), 512*1024)
			if rErr != nil {
				continue
			}
			var objYY struct {
				Name           string `json:"name"`
				Persistent     bool   `json:"persistent"`
				ParentObjectID *struct {
					Name string `json:"name"`
					Path string `json:"path"`
				} `json:"parentObjectId"`
			}
			if err := parseGameMakerJSON(raw, &objYY); err != nil {
				out.MalformedMetadata = append(out.MalformedMetadata, fmt.Sprintf("%s: %v", f.Path, err))
				continue
			}
			info := GameMakerObjectInfo{
				Name:       objYY.Name,
				YYPath:     f.Path,
				Persistent: objYY.Persistent,
				GMLEvents:  objEvents[objYY.Name],
			}
			if objYY.ParentObjectID != nil {
				info.ParentName = objYY.ParentObjectID.Name
			}
			out.Objects = append(out.Objects, info)
		} else if strings.HasPrefix(f.Path, "rooms/") {
			raw, rErr := readRegularFileBounded(filepath.Join(inv.GitRoot, filepath.FromSlash(f.Path)), 2*1024*1024)
			if rErr != nil {
				continue
			}
			var roomYY struct {
				CreationCodeFile string `json:"creationCodeFile"`
			}
			if err := parseGameMakerJSON(raw, &roomYY); err != nil {
				out.MalformedMetadata = append(out.MalformedMetadata, fmt.Sprintf("%s: %v", f.Path, err))
				continue
			}
			ccf := filepath.ToSlash(strings.TrimSpace(roomYY.CreationCodeFile))
			if ccf != "" && !tracked[ccf] {
				out.MissingDeclaredFiles = append(out.MissingDeclaredFiles, GameMakerMissingRef{
					DeclaredIn: f.Path,
					Field:      "creationCodeFile",
					TargetPath: ccf,
				})
			}
		}
	}

	sort.Slice(out.Objects, func(i, j int) bool { return out.Objects[i].Name < out.Objects[j].Name })
	return out, nil
}

func readRegularFileBounded(fullPath string, maxBytes int64) ([]byte, error) {
	fi, err := os.Lstat(fullPath)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("non-regular or symlink file forbidden")
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file size %d exceeds limit %d", fi.Size(), maxBytes)
	}
	return os.ReadFile(fullPath)
}
