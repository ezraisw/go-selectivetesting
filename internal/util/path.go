package util

import (
	"path/filepath"
	"strings"
)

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
