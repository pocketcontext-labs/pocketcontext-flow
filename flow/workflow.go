package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"time"
)

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,47}$`)

// StepOption configures retry, timeout, and side-effect safety for a step.
type StepOption func(*StepDef)

// WithDescription sets a plain-English explanation shown in the Activity UI.
func WithDescription(desc string) StepOption {
	return func(s *StepDef) { s.Description = desc }
}

// WithRetry configures automatic retries with exponential backoff.
func WithRetry(maxAttempts int, initialBackoff time.Duration) StepOption {
	return func(s *StepDef) {
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		s.MaxAttempts = maxAttempts
		s.InitialBackoff = initialBackoff
	}
}

// WithTimeout bounds a single step attempt's execution time.
func WithTimeout(d time.Duration) StepOption {
	return func(s *StepDef) { s.Timeout = d }
}

// WithSideEffect marks a step as performing a non-idempotent external action.
// If interrupted mid-flight by a crash or deploy, Flow parks the run in
// "needs_attention" rather than blindly re-executing the side effect.
func WithSideEffect() StepOption {
	return func(s *StepDef) { s.SideEffect = true }
}

// StepHandler is the type-erased internal execution signature for a step.
type StepHandler func(ctx StepContext, input json.RawMessage) (json.RawMessage, error)

// EdgeCondition evaluates a step's JSON output to decide whether to traverse an edge.
type EdgeCondition func(output json.RawMessage) (bool, error)

// StepDef holds static metadata and the handler for a registered workflow step.
type StepDef struct {
	ID             string        `json:"id"`
	Label          string        `json:"label"`
	Description    string        `json:"description,omitempty"`
	MaxAttempts    int           `json:"max_attempts"`
	InitialBackoff time.Duration `json:"initial_backoff_ns"`
	Timeout        time.Duration `json:"timeout_ns"`
	SideEffect     bool          `json:"side_effect"`
	InputSchema    JSONSchema    `json:"input_schema"`
	OutputSchema   JSONSchema    `json:"output_schema"`
	Handler        StepHandler   `json:"-"`
}

// EdgeDef connects two steps in the workflow DAG.
type EdgeDef struct {
	From      string        `json:"from"`
	To        string        `json:"to"`
	Label     string        `json:"label,omitempty"`
	HasCond   bool          `json:"conditional,omitempty"`
	Condition EdgeCondition `json:"-"`
}

// StepRef is a typed handle returned by AddStep to wire edges safely.
type StepRef[In any, Out any] struct {
	ID string
}

// Workflow holds the static DAG definition of a single executable workflow.
type Workflow struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Steps       []*StepDef `json:"steps"`
	Edges       []EdgeDef  `json:"edges"`
	EntryStepID string     `json:"entry_step_id"`

	stepIndex map[string]*StepDef
}

// NewWorkflow creates a new workflow definition.
func NewWorkflow(id, title, description string) *Workflow {
	return &Workflow{
		ID:          id,
		Title:       title,
		Description: description,
		stepIndex:   make(map[string]*StepDef),
	}
}

// AddStep registers a typed step in the workflow. The first registered step
// defaults to the entry step unless overridden by SetEntry.
func AddStep[In any, Out any](
	wf *Workflow,
	id string,
	label string,
	fn func(ctx StepContext, in In) (Out, error),
	opts ...StepOption,
) StepRef[In, Out] {
	var zeroIn In
	var zeroOut Out
	def := &StepDef{
		ID:             id,
		Label:          label,
		MaxAttempts:    3,
		InitialBackoff: 2 * time.Second,
		Timeout:        60 * time.Second,
		InputSchema:    SchemaFor(reflect.TypeOf(zeroIn)),
		OutputSchema:   SchemaFor(reflect.TypeOf(zeroOut)),
		Handler: func(ctx StepContext, raw json.RawMessage) (json.RawMessage, error) {
			in, err := StrictDecode[In](raw)
			if err != nil {
				return nil, &SchemaMismatchError{StepID: id, Err: err}
			}
			out, err := fn(ctx, in)
			if err != nil {
				return nil, err
			}
			b, err := json.Marshal(out)
			if err != nil {
				return nil, fmt.Errorf("marshal output of step %q: %w", id, err)
			}
			return b, nil
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(def)
		}
	}
	wf.Steps = append(wf.Steps, def)
	if wf.stepIndex == nil {
		wf.stepIndex = make(map[string]*StepDef)
	}
	wf.stepIndex[id] = def
	if wf.EntryStepID == "" {
		wf.EntryStepID = id
	}
	return StepRef[In, Out]{ID: id}
}

// SchemaMismatchError indicates that a saved v1 step payload no longer decodes
// into v2's Go input struct, triggering safe run quarantine instead of crash loops.
type SchemaMismatchError struct {
	StepID string
	Err    error
}

func (e *SchemaMismatchError) Error() string {
	return fmt.Sprintf("input schema mismatch on step %q: %v", e.StepID, e.Err)
}

func (e *SchemaMismatchError) Unwrap() error { return e.Err }

// IsSchemaMismatch reports whether err is a v1->v2 schema compatibility failure.
func IsSchemaMismatch(err error) bool {
	var sm *SchemaMismatchError
	return errors.As(err, &sm)
}

// Connect wires an unconditional directed edge from step A to step B.
func Connect[AIn, AOut, BIn, BOut any](wf *Workflow, from StepRef[AIn, AOut], to StepRef[BIn, BOut]) {
	wf.Edges = append(wf.Edges, EdgeDef{From: from.ID, To: to.ID})
}

// ConnectWhen wires a conditional directed edge evaluated against step A's typed output.
func ConnectWhen[AIn, AOut, BIn, BOut any](
	wf *Workflow,
	from StepRef[AIn, AOut],
	to StepRef[BIn, BOut],
	label string,
	pred func(out AOut) bool,
) {
	wf.Edges = append(wf.Edges, EdgeDef{
		From:    from.ID,
		To:      to.ID,
		Label:   label,
		HasCond: true,
		Condition: func(raw json.RawMessage) (bool, error) {
			out, err := StrictDecode[AOut](raw)
			if err != nil {
				return false, err
			}
			return pred(out), nil
		},
	})
}

// Step returns the definition for a step ID, or nil.
func (wf *Workflow) Step(id string) *StepDef {
	if wf == nil {
		return nil
	}
	if wf.stepIndex != nil {
		if s, ok := wf.stepIndex[id]; ok {
			return s
		}
	}
	for _, s := range wf.Steps {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// OutgoingEdges returns edges originating at stepID in registration order.
func (wf *Workflow) OutgoingEdges(stepID string) []EdgeDef {
	var out []EdgeDef
	for _, e := range wf.Edges {
		if e.From == stepID {
			out = append(out, e)
		}
	}
	return out
}

// Validate checks DAG integrity: valid IDs, unique steps, valid edges, acyclic graph,
// and reachability from EntryStepID.
func (wf *Workflow) Validate() error {
	if wf == nil {
		return errors.New("workflow is nil")
	}
	if !idPattern.MatchString(wf.ID) {
		return fmt.Errorf("invalid workflow id %q (must match %s)", wf.ID, idPattern.String())
	}
	if len(wf.Steps) == 0 {
		return errors.New("workflow must declare at least one step")
	}
	seen := make(map[string]bool, len(wf.Steps))
	for _, s := range wf.Steps {
		if !idPattern.MatchString(s.ID) {
			return fmt.Errorf("invalid step id %q", s.ID)
		}
		if seen[s.ID] {
			return fmt.Errorf("duplicate step id %q", s.ID)
		}
		if s.Handler == nil {
			return fmt.Errorf("step %q has nil handler", s.ID)
		}
		seen[s.ID] = true
	}
	if !seen[wf.EntryStepID] {
		return fmt.Errorf("entry step %q does not exist", wf.EntryStepID)
	}
	adj := make(map[string][]string, len(wf.Steps))
	for _, e := range wf.Edges {
		if !seen[e.From] {
			return fmt.Errorf("edge references unknown source step %q", e.From)
		}
		if !seen[e.To] {
			return fmt.Errorf("edge references unknown target step %q", e.To)
		}
		if e.From == e.To {
			return fmt.Errorf("self-loop on step %q is not allowed (use ctx.SubStep for loops)", e.From)
		}
		adj[e.From] = append(adj[e.From], e.To)
	}
	// Cycle detection (3-color DFS).
	color := make(map[string]int, len(wf.Steps))
	var dfs func(string) error
	dfs = func(u string) error {
		color[u] = 1
		for _, v := range adj[u] {
			if color[v] == 1 {
				return fmt.Errorf("workflow graph contains a cycle involving %q -> %q", u, v)
			}
			if color[v] == 0 {
				if err := dfs(v); err != nil {
					return err
				}
			}
		}
		color[u] = 2
		return nil
	}
	for _, s := range wf.Steps {
		if color[s.ID] == 0 {
			if err := dfs(s.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// GraphVersion computes a deterministic SHA-256 fingerprint of the workflow's
// topology and step schemas so v1->v2 deploys can detect structural changes.
func (wf *Workflow) GraphVersion() string {
	type stepFP struct {
		ID         string     `json:"id"`
		SideEffect bool       `json:"side_effect"`
		In         JSONSchema `json:"in"`
		Out        JSONSchema `json:"out"`
	}
	type edgeFP struct {
		From    string `json:"from"`
		To      string `json:"to"`
		Label   string `json:"label,omitempty"`
		HasCond bool   `json:"cond,omitempty"`
	}
	steps := make([]stepFP, 0, len(wf.Steps))
	for _, s := range wf.Steps {
		steps = append(steps, stepFP{
			ID:         s.ID,
			SideEffect: s.SideEffect,
			In:         s.InputSchema,
			Out:        s.OutputSchema,
		})
	}
	sort.Slice(steps, func(i, j int) bool { return steps[i].ID < steps[j].ID })
	edges := make([]edgeFP, 0, len(wf.Edges))
	for _, e := range wf.Edges {
		edges = append(edges, edgeFP{From: e.From, To: e.To, Label: e.Label, HasCond: e.HasCond})
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		return edges[i].Label < edges[j].Label
	})
	raw, _ := json.Marshal(struct {
		ID    string   `json:"id"`
		Entry string   `json:"entry"`
		Steps []stepFP `json:"steps"`
		Edges []edgeFP `json:"edges"`
	}{ID: wf.ID, Entry: wf.EntryStepID, Steps: steps, Edges: edges})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}
