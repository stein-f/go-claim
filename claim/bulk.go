package claim

import (
	"context"
	"errors"
	"fmt"
)

// BulkCreate creates one claim per spec, returning a Result for each.
//
// Behavior:
//
//   - Fetches the live platform fee once up front; reused for every
//     submission. If the admin rotates the fee mid-run, the contract's
//     verifyPayTxn rejects the group and the row's Result.Err carries
//     a "amount mismatch" error.
//
//   - With BulkOptions.EnsureOptins == true, opts the factory into
//     every distinct asset across all specs before submitting any
//     claims. Skips assets already opted in.
//
//   - With BulkOptions.StopOnError == true, halts at the first row
//     whose Result.Err != nil. The returned slice is truncated to the
//     completed rows.
//
//   - With BulkOptions.DryRun == true, no opt-ins or claims are
//     submitted. Each Result has Cost populated and Err == nil.
//
// Concurrency: submissions are sequential. The Algorand SDK's algod
// client and ATC aren't documented goroutine-safe for shared use, and
// network ordering matters for opt-ins anyway.
func (c *Client) BulkCreate(ctx context.Context, specs []ClaimSpec, opts BulkOptions) ([]Result, error) {
	if len(specs) == 0 {
		return nil, nil
	}

	cfg, err := c.FetchFactoryConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch factory config: %w", err)
	}

	if opts.EnsureOptins && !opts.DryRun {
		ids := distinctAssetIDs(specs)
		if err := c.EnsureOptins(ctx, ids); err != nil {
			return nil, fmt.Errorf("ensure opt-ins: %w", err)
		}
	}

	results := make([]Result, 0, len(specs))
	for i, spec := range specs {
		var r Result
		if opts.DryRun {
			r = Result{
				Spec: spec,
				Cost: CostFor(uint64(len(spec.Assets)), spec.AlgoAmount, cfg.ClaimFee),
			}
		} else {
			r, _ = c.CreateClaimWithFee(ctx, spec, cfg.ClaimFee)
		}
		results = append(results, r)

		if opts.OnResult != nil {
			opts.OnResult(i, len(specs), r)
		}

		if r.Err != nil && opts.StopOnError {
			return results, fmt.Errorf("stopped at row %d: %w", i, r.Err)
		}
	}

	if firstErr := firstError(results); firstErr != nil {
		// Aggregate: surface "some rows failed" without losing the
		// per-row details (caller still has the slice).
		return results, fmt.Errorf("%d/%d rows failed; first error: %w",
			countErrors(results), len(results), firstErr)
	}
	return results, nil
}

func distinctAssetIDs(specs []ClaimSpec) []uint64 {
	seen := make(map[uint64]struct{})
	out := make([]uint64, 0)
	for _, s := range specs {
		for _, a := range s.Assets {
			if a.AssetID == 0 {
				continue
			}
			if _, dup := seen[a.AssetID]; dup {
				continue
			}
			seen[a.AssetID] = struct{}{}
			out = append(out, a.AssetID)
		}
	}
	return out
}

func firstError(results []Result) error {
	for _, r := range results {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}

func countErrors(results []Result) int {
	n := 0
	for _, r := range results {
		if r.Err != nil {
			n++
		}
	}
	return n
}

// ErrBlockingPlanIssues is returned by SubmitPlan when the plan has at
// least one Severity == SeverityError finding. The plan should be
// resolved (or rebuilt) before retrying.
var ErrBlockingPlanIssues = errors.New("plan has blocking issues")
