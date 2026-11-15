// Package core — lifecycle (Fase 4): decay job + session keep-alive.
//
// Ports of src/core/ginapse.ts runDecayJob / mem_session_keep_alive and
// DECAY_PROFILES from src/core/types.ts.
package core

import (
	"fmt"
	"math"
	"time"
)

// DecayConfig / DECAY_PROFILES live in types.go (already ported).

// DecayJobResult — TS DecayJobResult (ginapse.ts).
type DecayJobResult struct {
	Updated  int64 `json:"updated"`
	Archived int64 `json:"archived"`
	Skipped  int64 `json:"skipped"`
}

// RunDecayJob — TS runDecayJob: recompute Ebbinghaus strength for every
// observation below the 0.5 threshold; archive those under the type's
// archive_threshold. Pinned memories are immune (TS local branch; the CF
// worker pins via a different flag set — same code path here).
func (c *GinapseCore) RunDecayJob() (DecayJobResult, error) {
	weak, err := c.store.GetWeak(0.5) // everything below 0.5 needs a check
	if err != nil {
		return DecayJobResult{}, err
	}
	var res DecayJobResult
	for _, obs := range weak {
		// Pinned memories are immune to archiving
		if obs.Pinned {
			res.Skipped++
			continue
		}
		profile, ok := DecayProfiles[obs.Type]
		if !ok {
			// TS: DECAY_PROFILES[obs.type] is undefined for unknown types →
			// TypeError thrown inside the loop, aborting the job. Port the
			// crash as an error return.
			return res, fmt.Errorf("decay: unknown obs type %q", obs.Type)
		}
		daysSinceAccess := float64(timeNowMs()-obs.LastAccessed) / 86_400_000.0
		stability := math.Log(float64(obs.AccessCount)+1) * profile.BaseStability
		strength := math.Exp(-daysSinceAccess / math.Max(stability, 1))

		if err := c.store.UpdateDecay(obs.ID, strength, obs.AccessCount, obs.LastAccessed); err != nil {
			return res, err
		}
		res.Updated++

		if strength < profile.ArchiveThreshold {
			if err := c.store.Archive(obs.ID); err != nil {
				return res, err
			}
			res.Archived++
		}
	}

	// Relations also decay (slower)
	// TODO: relation decay pass (TODO in TS too)

	return res, nil
}

// SessionKeepAliveTTL — TS: 30 * 60 * 1000.
const SessionKeepAliveTTL = 30 * 60 * 1000

// KeepAliveResult — TS return shape { expires_at }.
type KeepAliveResult struct {
	ExpiresAt int64 `json:"expires_at"`
}

// MemSessionKeepAlive — TS mem_session_keep_alive (v0.6): touch the session
// and report the new expiry. Unknown session → nil (null on the wire).
func (c *GinapseCore) MemSessionKeepAlive(sessionID string) (*KeepAliveResult, error) {
	now := time.Now().UnixMilli()
	touched, err := c.store.TouchSession(sessionID, now)
	if err != nil {
		return nil, err
	}
	if !touched {
		return nil, nil
	}
	return &KeepAliveResult{ExpiresAt: now + SessionKeepAliveTTL}, nil
}
