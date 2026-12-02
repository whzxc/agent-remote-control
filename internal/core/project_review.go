package core

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
)

func reviewProjectPath(workspace, name string) error {
	actual := projectPath(workspace, name)
	if !projectContains(workspace, actual) {
		return errors.New("OUTSIDE_WORKSPACE")
	}
	private, _ := canonicalProjectPath(root())
	for {
		target, err := canonicalProjectPath(actual)
		if err == nil {
			if private != "" && projectContains(private, target) {
				return errors.New("PRIVATE_RUNTIME_STATE")
			}
			if !projectContains(workspace, target) {
				return errors.New("OUTSIDE_WORKSPACE")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return projectIOReason(err)
		}
		parent := filepath.Dir(actual)
		if parent == actual {
			return errors.New("OUTSIDE_WORKSPACE")
		}
		actual = parent
	}
	if projectParentComponent(name) {
		return errors.New("PARENT_PATH_RESTRICTED")
	}
	return nil
}

func projectFilteredPaths(root string, paths []string, review bool, skips map[string]int) []string {
	if !review {
		return paths
	}
	out := []string{}
	for _, name := range paths {
		if err := reviewProjectPath(root, name); err != nil {
			skips[err.Error()]++
		} else {
			out = append(out, name)
		}
	}
	return out
}

func projectFilteredState(root string, source object, review bool, skips map[string]int) {
	if !review {
		return
	}
	if changes := arr(source["changes"]); changes != nil {
		source["changes"] = slices.DeleteFunc(slices.Clone(changes), func(row any) bool {
			for _, key := range []string{"path", "originalPath"} {
				if name, ok := field(row, key).(string); ok {
					if err := reviewProjectPath(root, name); err != nil {
						skips[err.Error()]++
						return true
					}
				}
			}
			return false
		})
	}
}
