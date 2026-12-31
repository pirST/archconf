package programs

import (
	"errors"
	"io"

	alpm "github.com/Jguer/dyalpm"

	"github.com/pirST/archconf/internal/pacman"
)

// repoCatalog is the read-only view of the pacman databases used to resolve
// repository packages and dependencies. It is implemented by pacmanRepo over
// libalpm and by fakes in tests.
type repoCatalog interface {
	// Close releases the libalpm handle.
	Close() error
	// LocalSatisfier reports whether an installed package satisfies dep.
	LocalSatisfier(dep string) bool
	// InstalledVersion returns the installed version of name, if installed.
	InstalledVersion(name string) (string, bool)
	// SyncSatisfier returns a repository package satisfying dep, if any.
	SyncSatisfier(dep string) (repoPkg, bool)
	// RepoTarget resolves an explicit target (package name, provider or group).
	RepoTarget(target string) (pkgs []repoPkg, found bool, err error)
	// PackageFileName returns the package name stored in a package file.
	PackageFileName(file string) (string, error)
	// CheckConflicts reports conflicts between the packages in a transaction.
	CheckConflicts(pkgs []repoPkg) error
}

// repoPkg is a repository package reduced to the data needed for resolution,
// display and conflict checks.
type repoPkg struct {
	Name     string
	Version  string
	Repo     string
	Depends  []string
	Provides []string
	Size     int64
	ISize    int64

	// pkg is the underlying libalpm package, used for conflict checks. It is
	// nil for packages built by tests.
	pkg alpm.Package
}

func repoPkgFromAlpm(pkg alpm.Package) repoPkg {
	result := repoPkg{
		Name:    pkg.Name(),
		Version: pkg.Version(),
		Size:    pkg.Size(),
		ISize:   pkg.ISize(),
		pkg:     pkg,
	}
	if db := pkg.DB(); db != nil {
		result.Repo = db.Name()
	}
	for _, dep := range pkg.Depends() {
		result.Depends = append(result.Depends, dep.String())
	}
	for _, provide := range pkg.Provides() {
		result.Provides = append(result.Provides, provide.String())
	}
	return result
}

// compareVersions compares the installed version with the available version
// using libalpm's version ordering: negative means installed is older, zero
// means equal, positive means installed is newer.
func compareVersions(installed, available string) int {
	return alpm.VerCmp(installed, available)
}

// pacmanRepo adapts the libalpm backend to repoCatalog.
type pacmanRepo struct {
	backend *pacman.Backend
}

func newPacmanRepo(stderr io.Writer) (repoCatalog, error) {
	backend, err := pacman.Open(stderr)
	if err != nil {
		return nil, err
	}
	return pacmanRepo{backend: backend}, nil
}

func (r pacmanRepo) Close() error {
	return r.backend.Close()
}

func (r pacmanRepo) LocalSatisfier(dep string) bool {
	return r.backend.LocalSatisfier(dep)
}

func (r pacmanRepo) InstalledVersion(name string) (string, bool) {
	pkg, ok := r.backend.InstalledPackage(name)
	if !ok {
		return "", false
	}
	return pkg.Version(), true
}

func (r pacmanRepo) SyncSatisfier(dep string) (repoPkg, bool) {
	pkg := r.backend.SyncSatisfier(dep)
	if pkg == nil {
		return repoPkg{}, false
	}
	return repoPkgFromAlpm(pkg), true
}

func (r pacmanRepo) RepoTarget(target string) ([]repoPkg, bool, error) {
	pkgs, err := r.backend.RepoTarget(target)
	if errors.Is(err, pacman.ErrTargetNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	result := make([]repoPkg, 0, len(pkgs))
	for _, pkg := range pkgs {
		result = append(result, repoPkgFromAlpm(pkg))
	}
	return result, true, nil
}

func (r pacmanRepo) PackageFileName(file string) (string, error) {
	pkg, err := r.backend.LoadPackageFile(file)
	if err != nil {
		return "", err
	}
	return pkg.Name(), nil
}

func (r pacmanRepo) CheckConflicts(pkgs []repoPkg) error {
	alpmPkgs := make([]alpm.Package, 0, len(pkgs))
	for _, pkg := range pkgs {
		if pkg.pkg != nil {
			alpmPkgs = append(alpmPkgs, pkg.pkg)
		}
	}
	return r.backend.CheckConflicts(alpmPkgs)
}
