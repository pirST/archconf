// Package pacman wraps libalpm (through dyalpm) for the archconf modules. It
// knows how to open the pacman databases, resolve repository packages and
// install packages with a libalpm transaction.
package pacman

import (
	"errors"
	"fmt"
	"io"
	"strings"

	alpm "github.com/Jguer/dyalpm"
	pacmanconf "github.com/Morganamilo/go-pacmanconf"
)

// ErrTargetNotFound is returned when an explicit target is not present in any
// configured repository (neither as a package nor as a group).
var ErrTargetNotFound = errors.New("target not found")

// Backend is an open libalpm handle with the pacman configuration applied.
type Backend struct {
	handle     alpm.Handle
	localDB    alpm.Database
	localCache alpm.PackageIterator
	installed  map[string]alpm.Package
	syncDBs    []alpm.Database
	stderr     io.Writer
}

// Open reads the pacman configuration with pacman-conf, initializes libalpm
// and registers the configured repositories.
func Open(stderr io.Writer) (*Backend, error) {
	conf, confStderr, err := pacmanconf.PacmanConf()
	if err != nil {
		if confStderr != "" {
			return nil, fmt.Errorf("reading pacman configuration: %w: %s", err, strings.TrimSpace(confStderr))
		}
		return nil, fmt.Errorf("reading pacman configuration: %w", err)
	}

	handle, err := alpm.Initialize(conf.RootDir, conf.DBPath)
	if err != nil {
		return nil, fmt.Errorf("initializing libalpm: %w", err)
	}
	if err := configureHandle(handle, conf, stderr); err != nil {
		_ = handle.Release()
		return nil, fmt.Errorf("configuring libalpm: %w", err)
	}

	localDB, err := handle.LocalDB()
	if err != nil {
		_ = handle.Release()
		return nil, fmt.Errorf("opening local package database: %w", err)
	}
	syncDBs, err := handle.SyncDBs()
	if err != nil {
		_ = handle.Release()
		return nil, fmt.Errorf("opening sync databases: %w", err)
	}

	localCache := localDB.PkgCache()
	installed := make(map[string]alpm.Package)
	for _, pkg := range localCache.Collect() {
		installed[pkg.Name()] = pkg
	}

	return &Backend{
		handle:     handle,
		localDB:    localDB,
		localCache: localCache,
		installed:  installed,
		syncDBs:    syncDBs,
		stderr:     stderr,
	}, nil
}

// Close releases the libalpm handle.
func (b *Backend) Close() error {
	return b.handle.Release()
}

// LocalSatisfier reports whether an installed package satisfies dep.
func (b *Backend) LocalSatisfier(dep string) bool {
	_, err := b.localCache.FindSatisfier(dep)
	return err == nil
}

// InstalledPackage returns the installed package with the given name.
func (b *Backend) InstalledPackage(name string) (alpm.Package, bool) {
	pkg, ok := b.installed[name]
	return pkg, ok
}

// SyncSatisfier returns a repository package satisfying dep, or nil.
func (b *Backend) SyncSatisfier(dep string) alpm.Package {
	return b.handle.FindDBSatisfier(b.syncDBs, dep)
}

// RepoTarget resolves an explicit target: an exact package name, a provider or
// a package group from the configured repositories.
func (b *Backend) RepoTarget(target string) ([]alpm.Package, error) {
	if pkg := b.handle.FindDBSatisfier(b.syncDBs, target); pkg != nil {
		return []alpm.Package{pkg}, nil
	}
	if group, err := b.handle.FindGroupPkgs(b.syncDBs, target); err == nil && len(group) > 0 {
		return group, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrTargetNotFound, target)
}

// CheckConflicts reports conflicts between packages in the given set.
func (b *Backend) CheckConflicts(pkgs []alpm.Package) error {
	if len(pkgs) == 0 {
		return nil
	}
	conflicts, err := b.handle.CheckConflicts(pkgs)
	if err != nil {
		return fmt.Errorf("checking package conflicts: %w", err)
	}
	if len(conflicts) == 0 {
		return nil
	}

	messages := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		msg := fmt.Sprintf("%s conflicts with %s", conflict.GetPackage1(), conflict.GetPackage2())
		if reason := conflict.GetReason(); reason != nil {
			if s := reason.ComputeString(); s != "" {
				msg += " (" + s + ")"
			}
		}
		messages = append(messages, msg)
		conflict.Free()
	}
	return fmt.Errorf("package conflicts detected:\n  %s", strings.Join(messages, "\n  "))
}

// LoadPackageFile loads a package from a local package file.
func (b *Backend) LoadPackageFile(file string) (alpm.Package, error) {
	return b.handle.LoadPackage(file, true, 0)
}

// InstallFiles installs the given local package files in one transaction.
func (b *Backend) InstallFiles(files []string) error {
	pkgs := make([]alpm.Package, 0, len(files))
	for _, file := range files {
		pkg, err := b.LoadPackageFile(file)
		if err != nil {
			return fmt.Errorf("loading package file %s: %w", file, err)
		}
		pkgs = append(pkgs, pkg)
	}
	return b.InstallPkgs(pkgs)
}

// InstallPkgs commits the given packages in a libalpm transaction.
func (b *Backend) InstallPkgs(pkgs []alpm.Package) error {
	return b.runTransaction(pkgs, 0)
}

// DownloadPkgs downloads the given packages into the package cache without
// installing them.
func (b *Backend) DownloadPkgs(pkgs []alpm.Package) error {
	return b.runTransaction(pkgs, alpm.TransFlagDownloadOnly)
}

func (b *Backend) runTransaction(pkgs []alpm.Package, flags alpm.TransactionFlag) error {
	if len(pkgs) == 0 {
		return nil
	}

	prepareMsg := "failed to prepare transaction"
	commitMsg := "failed to commit transaction"
	if flags&alpm.TransFlagDownloadOnly != 0 {
		prepareMsg = "failed to prepare download"
		commitMsg = "failed to download packages"
	}

	trans := alpm.NewTransaction(b.handle)
	if err := trans.Init(flags); err != nil {
		return fmt.Errorf("failed to initialize transaction: %w", err)
	}

	for _, pkg := range pkgs {
		if err := trans.AddPkg(pkg); err != nil {
			_ = trans.Release()
			return fmt.Errorf("failed to add %s to transaction: %w", pkg.Name(), err)
		}
	}

	missing, err := trans.Prepare()
	if err != nil {
		_ = trans.Release()
		return fmt.Errorf("%s: %w", prepareMsg, err)
	}
	for _, m := range missing {
		m.Free()
	}

	fileConflicts, err := trans.Commit()
	if err != nil {
		messages := make([]string, 0, len(fileConflicts))
		for _, conflict := range fileConflicts {
			messages = append(messages, fmt.Sprintf("%s: %s", conflict.GetTarget(), conflict.GetFile()))
			conflict.Free()
		}
		_ = trans.Release()
		if len(messages) > 0 {
			return fmt.Errorf("%s:\n  %s", commitMsg, strings.Join(messages, "\n  "))
		}
		return fmt.Errorf("%s: %w", commitMsg, err)
	}
	for _, conflict := range fileConflicts {
		conflict.Free()
	}

	if err := trans.Release(); err != nil {
		return fmt.Errorf("failed to release transaction: %w", err)
	}
	return nil
}

func configureHandle(h alpm.Handle, conf *pacmanconf.Config, stderr io.Writer) error {
	if err := h.SetLogCallbackFunc(func(level alpm.LogLevel, msg string) {
		if level == alpm.LogError || level == alpm.LogWarning {
			fmt.Fprintln(stderr, "libalpm:", msg)
		}
	}); err != nil {
		return fmt.Errorf("installing log callback: %w", err)
	}

	if err := h.SetQuestionCallbackFunc(makeQuestionHandler(h, stderr)); err != nil {
		return fmt.Errorf("installing question callback: %w", err)
	}

	// Show progress of package add/upgrade/downgrade/reinstall operations.
	if err := h.SetProgressCallbackFunc(progressPrinter(stderr)); err != nil {
		return fmt.Errorf("installing progress callback: %w", err)
	}

	if err := h.SetCacheDirs(conf.CacheDir); err != nil {
		return fmt.Errorf("setting cache directories: %w", err)
	}
	for _, dir := range conf.HookDir {
		if err := h.AddHookDir(dir); err != nil {
			return fmt.Errorf("adding hook directory %s: %w", dir, err)
		}
	}
	if err := h.SetGPGDir(conf.GPGDir); err != nil {
		return fmt.Errorf("setting GPG directory: %w", err)
	}
	if err := h.SetLogFile(conf.LogFile); err != nil {
		return fmt.Errorf("setting log file: %w", err)
	}
	if err := h.SetIgnorePkgs(conf.IgnorePkg); err != nil {
		return fmt.Errorf("setting ignored packages: %w", err)
	}
	if err := h.SetIgnoreGroups(conf.IgnoreGroup); err != nil {
		return fmt.Errorf("setting ignored groups: %w", err)
	}
	if err := h.SetArchitectures(conf.Architecture); err != nil {
		return fmt.Errorf("setting architectures: %w", err)
	}
	if err := h.SetNoUpgrades(conf.NoUpgrade); err != nil {
		return fmt.Errorf("setting no-upgrade paths: %w", err)
	}
	if err := h.SetNoExtracts(conf.NoExtract); err != nil {
		return fmt.Errorf("setting no-extract paths: %w", err)
	}
	if err := h.SetUseSyslog(conf.UseSyslog); err != nil {
		return fmt.Errorf("setting syslog: %w", err)
	}
	if err := h.SetCheckSpace(conf.CheckSpace); err != nil {
		return fmt.Errorf("setting disk space checks: %w", err)
	}

	for _, repo := range conf.Repos {
		db, err := h.RegisterSyncDB(repo.Name, 0)
		if err != nil {
			return fmt.Errorf("registering repository %s: %w", repo.Name, err)
		}
		if err := db.SetServers(repo.Servers); err != nil {
			return fmt.Errorf("setting servers for repository %s: %w", repo.Name, err)
		}
		if err := db.SetUsage(repoUsage(repo.Usage)); err != nil {
			return fmt.Errorf("setting usage for repository %s: %w", repo.Name, err)
		}
	}

	return nil
}

// progressPrinter renders one updating line per package. libalpm reports the
// same percentage many times, so only changes are printed and the line is
// completed once when the package reaches 100%.
func progressPrinter(w io.Writer) alpm.ProgressCallback {
	var (
		currentPkg  string
		lastPercent = -1
		done        bool
	)

	return func(operation int32, pkg string, percent int, _ uint64, _ uint64) {
		if operation < 0 || operation > 3 {
			return
		}
		if pkg != currentPkg {
			if currentPkg != "" && !done {
				fmt.Fprintln(w)
			}
			currentPkg = pkg
			lastPercent = -1
			done = false
		}
		if done {
			return
		}
		if percent < 0 {
			percent = 0
		}
		if percent > 100 {
			percent = 100
		}
		if percent == lastPercent {
			return
		}
		lastPercent = percent

		fmt.Fprintf(w, "\r%s %3d%%", pkg, percent)
		if percent == 100 {
			fmt.Fprintln(w)
			done = true
		}
	}
}

func repoUsage(usages []string) int {
	if len(usages) == 0 {
		return int(alpm.UsageAll)
	}
	var usage alpm.Usage
	for _, u := range usages {
		switch u {
		case "Sync":
			usage |= alpm.UsageSync
		case "Search":
			usage |= alpm.UsageSearch
		case "Install":
			usage |= alpm.UsageInstall
		case "Upgrade":
			usage |= alpm.UsageUpgrade
		case "All":
			usage |= alpm.UsageAll
		}
	}
	return int(usage)
}

// makeQuestionHandler answers libalpm questions that can be resolved without
// interrupting the flow. Provider choices default to the first candidate.
func makeQuestionHandler(h alpm.Handle, stderr io.Writer) alpm.QuestionCallback {
	return func(q alpm.Question) {
		qa := alpm.QuestionAny{Question: q}
		switch q.Type {
		case alpm.QuestionTypeInstallIgnorepkg:
			if qi, err := qa.QuestionInstallIgnorepkg(); err == nil {
				qi.SetInstall(true)
			}
		case alpm.QuestionTypeSelectProvider:
			if qp, err := qa.QuestionSelectProvider(); err == nil {
				providers := qp.Providers(h).Collect()
				if len(providers) > 0 {
					fmt.Fprintf(stderr, "warning: %s is provided by %d packages; selecting %s\n",
						qp.Dep(), len(providers), providers[0].Name())
					qp.SetUseIndex(0)
					return
				}
			}
			q.SetAnswerInt(0)
		default:
			q.SetAnswerInt(0)
		}
	}
}
