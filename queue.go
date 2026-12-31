package archconf

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

var (
	queueMu      sync.Mutex
	queue        []Resource
	queuedByKey  map[string]Resource
	activeByKey  map[string]Resource
	stageHookSeq int
)

// Register adds a resource to the current update queue and returns it. If a
// resource with the same Key is already queued, Register returns that existing
// resource instead of adding a duplicate. Provider packages use this to merge
// repeated declarations (for example, several App("...") calls) into one
// resource.
//
// Register is intended for provider packages. Configuration files normally
// use the functions exported by those packages.
func Register(r Resource) Resource {
	if r == nil {
		return nil
	}

	queueMu.Lock()
	defer queueMu.Unlock()

	if queuedByKey == nil {
		queuedByKey = make(map[string]Resource)
	}
	if key := r.Key(); key != "" {
		if existing, ok := queuedByKey[key]; ok {
			return existing
		}
		queuedByKey[key] = r
	}
	queue = append(queue, r)
	return r
}

// Lookup returns the queued resource with the given key, or nil if no such
// resource is registered in the current update. Provider packages use it for
// cross-resource validation.
func Lookup(key string) Resource {
	queueMu.Lock()
	defer queueMu.Unlock()
	if activeByKey != nil {
		if r, ok := activeByKey[key]; ok {
			return r
		}
	}
	return queuedByKey[key]
}

// activate makes the resources of the current Run available to Lookup. The
// queue itself is drained before validation, so provider packages need the
// active snapshot to inspect sibling resources during Validate, Plan and Apply.
func activate(resources []Resource) {
	queueMu.Lock()
	defer queueMu.Unlock()
	activeByKey = make(map[string]Resource, len(resources))
	for _, resource := range resources {
		if key := resource.Key(); key != "" {
			activeByKey[key] = resource
		}
	}
}

func deactivate() {
	queueMu.Lock()
	activeByKey = nil
	queueMu.Unlock()
}

// drainQueue removes and returns all currently registered resources. It is
// called once at the beginning of a Run.
func drainQueue() []Resource {
	queueMu.Lock()
	defer queueMu.Unlock()

	resources := queue
	queue = nil
	queuedByKey = nil
	stageHookSeq = 0
	return resources
}

// currentQueue returns a snapshot of the queue without draining it. It is used
// when a compiled configuration is re-executed in root-hook mode.
func currentQueue() []Resource {
	queueMu.Lock()
	defer queueMu.Unlock()
	return append([]Resource(nil), queue...)
}

func orderResources(resources []Resource) []Resource {
	ordered := append([]Resource(nil), resources...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Stage() < ordered[j].Stage()
	})
	return ordered
}

// Always registers a callback that runs on every update, after all resources,
// at StageFinal. It is skipped during --dry-run.
//
// The callback is arbitrary Go code. It should be used for work that cannot be
// expressed as a resource; system changes should normally be resources so that
// they are planned and confirmed. Use OnStage to choose a different stage.
func Always(fn HookFunc, opts ...HookOption) {
	registerStageHook(StageFinal, "always", fn, opts)
}

// OnStage registers a callback that runs on every update at the given stage.
// Callbacks are skipped during --dry-run.
//
// For code tied to a package, use the methods of programs.Package instead:
// PreInstall and PostInstall run only when the package is actually installed or
// updated, while Ensure runs after the package stage on every update. OnStage
// and Always are for actions that are not tied to a package handle.
func OnStage(stage Stage, fn HookFunc, opts ...HookOption) {
	registerStageHook(stage, fmt.Sprintf("stage-%d", stage), fn, opts)
}

func registerStageHook(stage Stage, defaultName string, fn HookFunc, opts []HookOption) {
	h := NewHook(fn, opts...)
	if h.Name == "" {
		h.Name = defaultName
	}

	if h.Root {
		h.ID = RootHookID(fmt.Sprintf("stage/%d", stage), h.Name, h.Fn)
	} else {
		queueMu.Lock()
		h.ID = fmt.Sprintf("stage/%d/%d", stage, stageHookSeq)
		stageHookSeq++
		queueMu.Unlock()
	}

	Register(&stageHook{stage: stage, hook: h})
}

// stageHook is the resource behind Always and OnStage.
type stageHook struct {
	stage Stage
	hook  Hook
}

func (s *stageHook) Key() string {
	return "hook:" + s.hook.ID
}

func (s *stageHook) Stage() Stage {
	return s.stage
}

func (s *stageHook) Validate() error {
	return s.hook.Validate()
}

func (s *stageHook) Plan(context.Context, *Env) (Plan, error) {
	return &hookPlan{hook: s.hook}, nil
}

func (s *stageHook) Apply(ctx context.Context, env *Env, _ Plan) error {
	return env.RunHook(ctx, s.hook)
}

func (s *stageHook) Hooks() []Hook {
	return []Hook{s.hook}
}

type hookPlan struct {
	hook Hook
}

func (p *hookPlan) Empty() bool {
	return false
}

func (p *hookPlan) Title() string {
	return "Hook"
}

func (p *hookPlan) Summary() string {
	return fmt.Sprintf("run %q", p.hook.Name)
}

func (p *hookPlan) Details() []string {
	var details []string
	if p.hook.Root {
		details = append(details, "requires root (sudo)")
	}
	if p.hook.Condition != nil {
		details = append(details, "runs only if its condition is met")
	}
	return details
}
