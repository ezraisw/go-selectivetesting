package util

import (
	"os"
	"path/filepath"
	"strings"
)

// Exists reports whether there is something at a path, which can also be a symlink that leads nowhere.
func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// IsBelow reports whether a path is somewhere below a folder.
func IsBelow(path, folder string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(folder, string(filepath.Separator))+string(filepath.Separator)) && path != folder
}

// RelativeTo returns the path of a file from a folder, separated by slashes. It starts with "../" for files outside of the
// folder.
func RelativeTo(folder, file string) string {
	rel, err := filepath.Rel(folder, file)
	if err != nil {
		return filepath.ToSlash(file)
	}
	return filepath.ToSlash(rel)
}

func IsWithinPath(basePath, targetPath string) bool {
	relPath, err := filepath.Rel(basePath, targetPath)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(relPath, "../")
}

func IsSubPackage(basePkg, targetPkg string) bool {
	return IsWithinPath("/"+basePkg, "/"+targetPkg)
}

// MatchPkgPattern reports whether pkgPath is pkgPattern or, if the pattern ends with "/...", is at or below it.
func MatchPkgPattern(pkgPattern, pkgPath string) bool {
	if parent, ok := strings.CutSuffix(pkgPattern, "/..."); ok {
		return pkgPath == parent || strings.HasPrefix(pkgPath, parent+"/")
	}
	return pkgPattern == pkgPath
}

func RelatifyPath(basePath, targetPath string) string {
	relPath, err := filepath.Rel(basePath, targetPath)
	if err != nil {
		return targetPath
	}
	if strings.HasPrefix(relPath, "../") {
		return targetPath
	}
	return "./" + relPath
}
