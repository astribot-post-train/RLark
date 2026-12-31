package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// DefaultRobotAssetsRoot is the default KPFS root directory holding
	// versioned robot asset packs (<root>/<robot_type>/<sdk_version>).
	DefaultRobotAssetsRoot = "/mnt/xc_kpfs/regular/post_train/agent_sim/robots"

	maxDefaultSpecBytes = 256 << 10
)

var assetSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// AssetEntry describes a single robot_type/sdk_version asset pack.
type AssetEntry struct {
	RobotType   string         `json:"robot_type"`
	SDKVersion  string         `json:"sdk_version"`
	KPFSPath    string         `json:"kpfs_path"`
	DefaultSpec map[string]any `json:"default_spec,omitempty"`
}

// AssetIndex lists available AgentSim robot asset packs.
type AssetIndex interface {
	ListAssets(ctx context.Context, robotType, sdkVersion string) ([]AssetEntry, error)
}

// FSAssetIndex scans a local or KPFS-mounted directory tree safely without
// allowing path traversal or symlink escapes outside root.
type FSAssetIndex struct {
	root string
}

// NewFSAssetIndex constructs an FSAssetIndex rooted at root (defaults to
// DefaultRobotAssetsRoot when empty). It performs no filesystem I/O.
func NewFSAssetIndex(root string) *FSAssetIndex {
	return &FSAssetIndex{root: cmp.Or(strings.TrimSpace(root), DefaultRobotAssetsRoot)}
}

// ListAssets scans <root>/<robot_type>/<sdk_version>. A missing root returns an
// empty slice with nil error so the MCP server degrades cleanly when KPFS is
// not mounted. Invalid filter segments are rejected.
func (idx *FSAssetIndex) ListAssets(ctx context.Context, robotType, sdkVersion string) ([]AssetEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	robotFilter := strings.TrimSpace(robotType)
	sdkFilter := strings.TrimSpace(sdkVersion)
	if robotFilter != "" {
		if err := validateAssetSegment("robot_type", robotFilter); err != nil {
			return nil, err
		}
	}
	if sdkFilter != "" {
		if err := validateAssetSegment("sdk_version", sdkFilter); err != nil {
			return nil, err
		}
	}

	absRoot, err := filepath.Abs(idx.root)
	if err != nil {
		return nil, fmt.Errorf("resolve assets root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AssetEntry{}, nil
		}
		return nil, fmt.Errorf("inspect assets root: %w", err)
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AssetEntry{}, nil
		}
		return nil, fmt.Errorf("stat assets root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("assets root %q is not a directory", idx.root)
	}

	robotDirs, err := os.ReadDir(realRoot)
	if err != nil {
		return nil, fmt.Errorf("read assets root: %w", err)
	}

	entries := []AssetEntry{}
	for _, robotDir := range robotDirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rName := robotDir.Name()
		if strings.HasPrefix(rName, ".") || validateAssetSegment("robot_type", rName) != nil {
			continue
		}
		if robotFilter != "" && rName != robotFilter {
			continue
		}
		robotPath, ok := safeChildDir(realRoot, filepath.Join(realRoot, rName))
		if !ok {
			continue
		}

		sdkDirs, err := os.ReadDir(robotPath)
		if err != nil {
			continue
		}
		for _, sdkDir := range sdkDirs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			sName := sdkDir.Name()
			if strings.HasPrefix(sName, ".") || validateAssetSegment("sdk_version", sName) != nil {
				continue
			}
			if sdkFilter != "" && sName != sdkFilter {
				continue
			}
			sdkPath, ok := safeChildDir(realRoot, filepath.Join(robotPath, sName))
			if !ok {
				continue
			}
			spec, _ := loadDefaultSpec(realRoot, sdkPath)
			entries = append(entries, AssetEntry{
				RobotType:   rName,
				SDKVersion:  sName,
				KPFSPath:    filepath.ToSlash(filepath.Join(idx.root, rName, sName)),
				DefaultSpec: spec,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].RobotType != entries[j].RobotType {
			return entries[i].RobotType < entries[j].RobotType
		}
		return entries[i].SDKVersion < entries[j].SDKVersion
	})
	return entries, nil
}

func validateAssetSegment(field, value string) error {
	if value == "" || value == "." || value == ".." || strings.Contains(value, "..") || !assetSegmentPattern.MatchString(value) {
		return fmt.Errorf("invalid %s %q: must match %s and must not contain traversal segments", field, value, assetSegmentPattern.String())
	}
	return nil
}

func safeChildDir(realRoot, candidate string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil || !isWithinRoot(realRoot, resolved) {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return resolved, true
}

func isWithinRoot(realRoot, target string) bool {
	rel, err := filepath.Rel(realRoot, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func loadDefaultSpec(realRoot, sdkDir string) (map[string]any, error) {
	for _, filename := range []string{"default_spec.json", "default_spec.yaml"} {
		candidate := filepath.Join(sdkDir, filename)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || !isWithinRoot(realRoot, resolved) {
			continue
		}
		f, err := os.Open(resolved)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxDefaultSpecBytes))
		_ = f.Close()
		if readErr != nil || len(data) == 0 {
			continue
		}
		var spec map[string]any
		if strings.HasSuffix(filename, ".json") {
			if err := json.Unmarshal(data, &spec); err == nil {
				return spec, nil
			}
		} else {
			if err := yaml.Unmarshal(data, &spec); err == nil {
				return spec, nil
			}
		}
	}
	return nil, os.ErrNotExist
}
