package programs

import (
	"strings"

	aurinfo "github.com/Jguer/aur"
	alpm "github.com/Jguer/dyalpm"
)

// splitDep splits a dependency or provision string into its name, comparison
// operator and version.
func splitDep(dep string) (name, mod, version string) {
	idx := strings.IndexAny(dep, "<>=")
	if idx == -1 {
		return dep, "", ""
	}
	name = dep[:idx]
	rest := dep[idx:]
	switch {
	case strings.HasPrefix(rest, ">="):
		mod, version = ">=", rest[2:]
	case strings.HasPrefix(rest, "<="):
		mod, version = "<=", rest[2:]
	case strings.HasPrefix(rest, "="):
		mod, version = "=", rest[1:]
	case strings.HasPrefix(rest, ">"):
		mod, version = ">", rest[1:]
	case strings.HasPrefix(rest, "<"):
		mod, version = "<", rest[1:]
	}
	return name, mod, version
}

func verSatisfies(version, mod, want string) bool {
	switch mod {
	case "=":
		return alpm.VerCmp(version, want) == 0
	case ">=":
		return alpm.VerCmp(version, want) >= 0
	case "<=":
		return alpm.VerCmp(version, want) <= 0
	case ">":
		return alpm.VerCmp(version, want) > 0
	case "<":
		return alpm.VerCmp(version, want) < 0
	default:
		return true
	}
}

func pkgSatisfies(name, version, dep string) bool {
	depName, depMod, depVersion := splitDep(dep)
	if depName != name {
		return false
	}
	return verSatisfies(version, depMod, depVersion)
}

// provideSatisfies mirrors libalpm: an unversioned provision only satisfies an
// unversioned dependency, and a versioned provision is stored in "name=ver"
// form.
func provideSatisfies(provide, dep string) bool {
	provideName, provideMod, provideVersion := splitDep(provide)
	depName, depMod, depVersion := splitDep(dep)
	if provideName != depName {
		return false
	}
	if depMod == "" {
		return true
	}
	if provideMod != "=" {
		return false
	}
	return verSatisfies(provideVersion, depMod, depVersion)
}

func satisfiesPackage(dep, name, version string, provides []string) bool {
	if pkgSatisfies(name, version, dep) {
		return true
	}
	for _, provide := range provides {
		if provideSatisfies(provide, dep) {
			return true
		}
	}
	return false
}

func satisfiesAUR(dep string, pkg *aurinfo.Pkg) bool {
	return satisfiesPackage(dep, pkg.Name, pkg.Version, pkg.Provides)
}

// findSatisfier returns the first package in pkgs that satisfies dep, or nil.
// It mirrors libalpm's FindSatisfier for the packages already selected in a
// plan.
func findSatisfier(pkgs []repoPkg, dep string) *repoPkg {
	for i := range pkgs {
		p := &pkgs[i]
		if satisfiesPackage(dep, p.Name, p.Version, p.Provides) {
			return p
		}
	}
	return nil
}
