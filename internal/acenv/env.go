// Package acenv defines the environment variables and internal arguments
// shared by the ac command and the configuration runtime.
package acenv

const (
	// DryRun asks the compiled configuration to build a plan and exit without
	// applying it.
	DryRun = "ARCHCONF_DRY_RUN"
	// Yes skips the confirmation prompt.
	Yes = "ARCHCONF_YES"
	// NoUpgrade asks package resources to install missing packages but not to
	// upgrade already installed ones.
	NoUpgrade = "ARCHCONF_NO_UPGRADE"
	// NoRefresh asks package resources not to refresh package databases before
	// planning. Dry-run implies no refresh as well.
	NoRefresh = "ARCHCONF_NO_REFRESH"
	// CacheURL is the HTTP cache base URL for downloaded packages and package
	// databases. It is set by ac update from --cache.
	CacheURL = "ARCHCONF_CACHE_URL"
	// ACBin is the absolute path of the ac executable, used to build pacman's
	// XferCommand for the internal `ac _xfer` cache helper.
	ACBin = "ARCHCONF_AC_BIN"
	// AppliedMarker is the path of a marker file written by the configuration
	// runtime after Apply or Run completes successfully. The ac command uses it
	// to detect a configuration that never completed archconf.Apply.
	AppliedMarker = "ARCHCONF_APPLIED_MARKER"

	// RootHookID is set in the environment of a compiled configuration when it
	// is started by sudo to execute one root-requiring hook. Using an
	// environment variable keeps os.Args untouched for configuration code.
	RootHookID = "ARCHCONF_ROOT_HOOK_ID"

	// RootHookResult is set in the environment of a root-hook process. The
	// runtime writes this marker after the selected hook succeeds; the parent
	// process uses it to detect a child that exited successfully while
	// ignoring a hook error.
	RootHookResult = "ARCHCONF_ROOT_HOOK_RESULT"
)
