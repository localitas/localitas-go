package client

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// CronSpec is an app's cron.json: the jobs core schedules for it. Core reads
// it when it registers the app and keeps the app's jobs in step with it.
type CronSpec struct {
	Jobs []CronJob `json:"jobs"`
}

// CronJob is one scheduled call core makes to the app. Unset fields take
// core's defaults (method POST, timeout 30s, 3 attempts with exponential
// backoff, no notification).
type CronJob struct {
	ID string `json:"id"`
	// Name is what the cluster's roles know the job by: lowercase letters,
	// digits, "-", "_" and ".", one job of that name per app. An admin's
	// role names the jobs that may take it ("sync*"); a job without a name
	// takes only roles that list no jobs.
	Name string `json:"name,omitempty"`
	// Tags group jobs for roles: a role listing tags takes the jobs that
	// carry at least one of them.
	Tags        []string          `json:"tags,omitempty"`
	Path        string            `json:"path"`
	Schedule    string            `json:"schedule"`
	Description string            `json:"description,omitempty"`
	Method      string            `json:"method,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        json.RawMessage   `json:"body,omitempty"`
	Timeout     string            `json:"timeout,omitempty"`
	Retry       *CronRetry        `json:"retry,omitempty"`
	Auth        *CronAuth         `json:"auth,omitempty"`
	NotifyLevel string            `json:"notify_level,omitempty"`
	// ExecutionStrategy is where the job runs: StrategyRaftLeader (the
	// default), StrategyAnyNode or StrategyAllNodes. A cron job names no
	// node, so core refuses StrategyLocalOnly.
	ExecutionStrategy string `json:"execution_strategy,omitempty"`
}

type CronRetry struct {
	MaxAttempts       int     `json:"max_attempts,omitempty"`
	Backoff           string  `json:"backoff,omitempty"`
	InitialDelay      string  `json:"initial_delay,omitempty"`
	MaxDelay          string  `json:"max_delay,omitempty"`
	BackoffMultiplier float64 `json:"backoff_multiplier,omitempty"`
}

// CronAuth has core send a vault credential with the job's call.
type CronAuth struct {
	VaultCredentialID string `json:"vault_credential_id,omitempty"`
	HeaderName        string `json:"header_name,omitempty"`
	HeaderPrefix      string `json:"header_prefix,omitempty"`
}

// JSONBody encodes a job's body from the request type of the handler it
// calls, so a job's body is never shaped apart from what its handler reads.
// It panics on a value that cannot encode: a programming error, caught when
// the spec is built.
func JSONBody(req any) json.RawMessage {
	b, err := json.Marshal(req)
	if err != nil {
		panic(fmt.Sprintf("cron body %T: %v", req, err))
	}
	return b
}

// Check refuses what core refuses when it reads the spec, and a job with no
// name, which no role that names jobs can take: each job a name of
// lowercase letters, digits, "-", "_" and "." (first a letter or digit),
// no two jobs of one name, no tag twice on one job, each tag such a word.
// Call it in the app's tests.
func (s CronSpec) Check() error {
	named := make(map[string]string, len(s.Jobs))
	for _, j := range s.Jobs {
		if j.Name == "" {
			return fmt.Errorf("job %q has no name: a role that names jobs cannot take it", j.ID)
		}
		if !validJobWord(j.Name) {
			return fmt.Errorf(`job %q: name %q is not lowercase letters, digits, "-", "_" and "."`, j.ID, j.Name)
		}
		if other, taken := named[j.Name]; taken {
			return fmt.Errorf("job %q: name %q is also the name of job %q", j.ID, j.Name, other)
		}
		named[j.Name] = j.ID
		seen := make(map[string]bool, len(j.Tags))
		for _, tag := range j.Tags {
			if !validJobWord(tag) {
				return fmt.Errorf(`job %q: tags: %q is not lowercase letters, digits, "-", "_" and "."`, j.ID, tag)
			}
			if seen[tag] {
				return fmt.Errorf("job %q: tags: %q is listed twice", j.ID, tag)
			}
			seen[tag] = true
		}
	}
	return nil
}

// validJobWord is core's rule for the name of a job and its tags.
func validJobWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		lowerOrDigit := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !lowerOrDigit && (i == 0 || c != '-' && c != '_' && c != '.') {
			return false
		}
	}
	return true
}

// ServeHTTP serves the spec as the app's cron.json.
func (s CronSpec) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(s); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
