package claim

import (
	"context"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/types"
)

// PlanBulk projects a list of ClaimSpecs into a Plan without sending
// txns. Performs both local invariant checks (slot dedupe, address
// parse, deadline range) and network checks (factory opt-in state for
// every referenced asset, creator balance vs. grand total).
//
// On returned Plan.HasBlockingIssues() == true, BulkCreate will refuse
// to submit unless the caller passes a future "Force" option (not yet
// implemented). Treat issues as a punch list to resolve, not advisory.
func (c *Client) PlanBulk(ctx context.Context, specs []ClaimSpec) (Plan, error) {
	cfg, err := c.FetchFactoryConfig(ctx)
	if err != nil {
		return Plan{}, fmt.Errorf("fetch factory config: %w", err)
	}

	now, err := c.algodNowUnix(ctx)
	if err != nil {
		return Plan{}, err
	}

	creator := c.creator.Address.String()

	plan := Plan{Items: make([]PlanItem, len(specs))}

	// Per-row local validation + cost.
	assetIDs := make(map[uint64]struct{})
	for i, spec := range specs {
		item := PlanItem{Spec: spec, Cost: CostFor(uint64(len(spec.Assets)), spec.AlgoAmount, cfg.ClaimFee)}
		item.Issues = validateSpecForPlan(spec, i, creator, now)
		plan.Items[i] = item

		plan.TotalPlatformFee += item.Cost.PlatformFee
		plan.TotalLockedMBR += item.Cost.LockedMBR
		plan.TotalChildFund += item.Cost.ChildFunding
		plan.TotalAlgoBundle += item.Cost.AlgoBundle
		plan.GrandTotal += item.Cost.Total()

		for _, s := range spec.Assets {
			if s.AssetID != 0 {
				assetIDs[s.AssetID] = struct{}{}
			}
		}
	}

	// Opt-in check — one box lookup per distinct asset.
	for id := range assetIDs {
		ok, _ := c.IsOptedIn(ctx, id)
		if !ok {
			plan.UnoptedInAssets = append(plan.UnoptedInAssets, id)
		}
	}

	// Creator balance check. Each createClaim costs Total() + txn fees;
	// we don't try to compute exact fees per group (depends on slot
	// count), but a rough check against GrandTotal catches the worst
	// "wallet empty" mistake. Bulk fee overhead is at most ~30k µALGO
	// per claim (axfers + pmt + appcall@20k + 2 noops@1k), so we add a
	// 30k slack per spec.
	info, err := c.algod.AccountInformation(creator).Do(ctx)
	if err != nil {
		plan.Issues = append(plan.Issues, Issue{
			Severity: SeverityWarning,
			Code:     "balance-unknown",
			Message:  fmt.Sprintf("could not read creator balance: %v", err),
			Index:    -1,
		})
	} else {
		feeSlack := uint64(len(specs)) * 30_000
		need := plan.GrandTotal + feeSlack
		if info.Amount < need {
			plan.Issues = append(plan.Issues, Issue{
				Severity: SeverityError,
				Code:     "balance-too-low",
				Message: fmt.Sprintf(
					"creator balance %d µALGO < required %d (claims %d + ~%d fee slack)",
					info.Amount, need, plan.GrandTotal, feeSlack,
				),
				Index: -1,
			})
		}
	}

	return plan, nil
}

func validateSpecForPlan(s ClaimSpec, index int, creator string, nowUnix uint64) []Issue {
	var out []Issue
	if s.Claimee == "" {
		out = append(out, Issue{Severity: SeverityError, Code: "claimee-empty", Message: "claimee is required", Index: index})
		return out
	}
	if _, err := types.DecodeAddress(s.Claimee); err != nil {
		out = append(out, Issue{Severity: SeverityError, Code: "claimee-invalid", Message: err.Error(), Index: index})
		return out
	}
	if s.Claimee == creator {
		out = append(out, Issue{Severity: SeverityError, Code: "claimee-is-creator", Message: "claimee equals creator — contract rejects self-targeted claims", Index: index})
	}
	if len(s.Assets) > MaxAssetsPerClaim {
		out = append(out, Issue{Severity: SeverityError, Code: "too-many-assets", Message: fmt.Sprintf("%d > %d", len(s.Assets), MaxAssetsPerClaim), Index: index})
	}
	if len(s.Assets) == 0 && s.AlgoAmount == 0 {
		out = append(out, Issue{Severity: SeverityError, Code: "empty-bundle", Message: "no assets and no ALGO bundled", Index: index})
	}
	seen := make(map[uint64]struct{}, len(s.Assets))
	for j, a := range s.Assets {
		if a.AssetID == 0 {
			out = append(out, Issue{Severity: SeverityError, Code: "asset-id-zero", Message: fmt.Sprintf("slot %d: asset id is 0", j), Index: index})
			continue
		}
		if a.Amount == 0 {
			out = append(out, Issue{Severity: SeverityError, Code: "amount-zero", Message: fmt.Sprintf("slot %d (asset %d): amount is 0", j, a.AssetID), Index: index})
		}
		if _, dup := seen[a.AssetID]; dup {
			out = append(out, Issue{Severity: SeverityError, Code: "duplicate-asset", Message: fmt.Sprintf("asset %d appears in multiple slots", a.AssetID), Index: index})
		}
		seen[a.AssetID] = struct{}{}
	}
	if s.DeadlineUnix > 0 {
		// Contract bounds; we apply them against the chain's
		// latestTimestamp at PlanBulk time. Block latency could narrow
		// the lower bound by a few seconds, so we add 60s headroom and
		// warn instead of erroring on the very tight cases.
		if s.DeadlineUnix < nowUnix+MinClaimDuration {
			out = append(out, Issue{
				Severity: SeverityError,
				Code:     "deadline-too-near",
				Message:  fmt.Sprintf("deadline %d < now+%d (%d) — contract floor is %d seconds", s.DeadlineUnix, MinClaimDuration, nowUnix+MinClaimDuration, MinClaimDuration),
				Index:    index,
			})
		} else if s.DeadlineUnix < nowUnix+MinClaimDuration+60 {
			out = append(out, Issue{
				Severity: SeverityWarning,
				Code:     "deadline-close-to-floor",
				Message:  "deadline within 60s of contract floor — may revert if block latency pushes latestTimestamp forward",
				Index:    index,
			})
		}
		if s.DeadlineUnix > nowUnix+MaxClaimDuration {
			out = append(out, Issue{
				Severity: SeverityError,
				Code:     "deadline-too-far",
				Message:  fmt.Sprintf("deadline %d > now+%d (%d) — contract ceiling is 1 year", s.DeadlineUnix, MaxClaimDuration, nowUnix+MaxClaimDuration),
				Index:    index,
			})
		}
	}
	if s.CreatorFee > PlatformFeeMax*10 {
		// Soft sanity check — contract doesn't bound creator_fee, but
		// a value 10× the platform fee ceiling almost certainly means
		// the caller typed ALGO instead of µALGO. Warn, don't error.
		out = append(out, Issue{
			Severity: SeverityWarning,
			Code:     "creator-fee-suspicious",
			Message:  fmt.Sprintf("creator_fee %d µALGO ≈ %d ALGO — typo? (expected µALGO units)", s.CreatorFee, s.CreatorFee/1_000_000),
			Index:    index,
		})
	}
	return out
}

// algodNowUnix returns latestTimestamp from algod /status. Used to
// gate deadline validation against the chain's clock rather than the
// caller's local clock.
func (c *Client) algodNowUnix(ctx context.Context) (uint64, error) {
	status, err := c.algod.Status().Do(ctx)
	if err != nil {
		return 0, fmt.Errorf("algod status: %w", err)
	}
	block, err := c.algod.Block(status.LastRound).Do(ctx)
	if err != nil {
		return 0, fmt.Errorf("algod block %d: %w", status.LastRound, err)
	}
	if ts := block.TimeStamp; ts > 0 {
		return uint64(ts), nil
	}
	return 0, nil
}
