# go-composable-claim

Go library and CLI for creating Algorand [ComposableClaim] claims in
bulk. Drop in a CSV of recipients and assets; the library handles
factory opt-ins, atomic-group construction, MBR math, and per-row
validation.

[ComposableClaim]: https://github.com/steinfletcher/composable-claim

## What it does

ComposableClaim is a factory contract that lets a creator escrow a
bundle (up to 5 assets + ALGO) addressed to a specific claimee. The
claimee redeems on their own time; the creator can cancel (subject to
an optional deadline). Typical use cases:

- NFT projects airdropping prize bundles to tournament winners.
- Game studios distributing in-game ASA + NFT bundles to specific
  player addresses.
- Any "creator deposits X for recipient Y" flow where Y collects later.

This library wraps the factory's ABI for Go programs. It builds the
right atomic groups (axfers + pmt + appCall + noops), computes the
exact MBR + platform-fee pmt the contract expects, and lets you go
from a list of `ClaimSpec` to live on-chain claims with one call.

## Install

```bash
go get github.com/steinfletcher/go-composable-claim/claim
```

CLI:

```bash
go install github.com/steinfletcher/go-composable-claim/cmd/claim@latest
```

## Quick start (library)

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/algorand/go-algorand-sdk/v2/crypto"
    "github.com/algorand/go-algorand-sdk/v2/mnemonic"
    "github.com/steinfletcher/go-composable-claim/claim"
)

func main() {
    sk, _ := mnemonic.ToPrivateKey(os.Getenv("CLAIM_MNEMONIC"))
    acct, _ := crypto.AccountFromPrivateKey(sk)

    cli, err := claim.New(
        claim.WithNetwork(claim.Mainnet),
        claim.WithCreator(acct),
    )
    if err != nil {
        log.Fatal(err)
    }

    specs := []claim.ClaimSpec{
        {
            Claimee: "RECIPIENT_ADDRESS_HERE",
            Assets:  []claim.BundleAsset{{AssetID: 1234567890, Amount: 1}},
        },
        {
            Claimee:    "ANOTHER_RECIPIENT",
            AlgoAmount: 1_000_000, // 1 ALGO
        },
    }

    plan, err := cli.PlanBulk(context.Background(), specs)
    if err != nil {
        log.Fatal(err)
    }
    if plan.HasBlockingIssues() {
        log.Fatalf("plan blocked: %+v", plan)
    }

    results, err := cli.BulkCreate(context.Background(), specs, claim.BulkOptions{
        EnsureOptins: true,
        OnResult: func(i, n int, r claim.Result) {
            log.Printf("[%d/%d] app=%d err=%v", i+1, n, r.ChildAppID, r.Err)
        },
    })
    if err != nil {
        log.Fatal(err)
    }
    log.Printf("created %d claims", len(results))
}
```

## Quick start (CLI)

```bash
export CLAIM_MNEMONIC="twenty five word algorand mnemonic ..."

# Dry-run: validate + estimate cost; reports any rows that would revert.
claim plan --csv prizes.csv

# Create claims, opting the factory into any new assets first.
claim create --csv prizes.csv --ensure-optins
```

## CSV format

One claim per row. The first row is the header. Column names are
case-insensitive; hyphens and spaces normalise to underscores.

| Column | Required | Description |
|--------|----------|-------------|
| `claimee` | yes | Base32 Algorand address of the recipient. |
| `asset_1_id` ... `asset_5_id` | optional | Asset id for slot N (1..5). |
| `asset_1_amount` ... `asset_5_amount` | optional | Amount for slot N. Defaults to 1 if id is set and amount is blank (NFT-friendly). |
| `algo_amount` | optional | µALGO bundled into the claim. Default 0. |
| `creator_fee` | optional | µALGO the claimee pays the creator on redeem. Default 0 (free). |
| `deadline_unix` | optional | Claim deadline in Unix seconds. `0` (default) = open-ended; `>0` = committed mode (creator locked out of cancel until deadline). |

Numbers may use underscores for readability (`1_000_000`).

See [`testdata/example.csv`](testdata/example.csv) for a worked example.

## How a claim is created

Each `createClaim` is a single atomic group:

```
[axfer_0..N → factory, pmt → factory, appCall (createClaim), noop, noop]
```

- **Axfers** transfer the bundle assets from the creator to the factory.
- **Pmt** to the factory covers the platform fee, the factory's per-claim
  MBR, the child app's funding (sized to populated slot count), and any
  bundled ALGO. The contract's `verifyPayTxn` rejects the group if the
  amount is off by even 1 µALGO — the library computes it from the live
  factory fee.
- **AppCall** is the factory's `createClaim` method. It spawns a child
  `ClaimLogic` app via inner txn, seals the bundle's terms, and
  forwards each axfer to the child.
- **Noops** pool opcode and reference budget. The factory's 5-slot
  loops and 10 pairwise duplicate-id checks exceed the 700-op per-call
  cap; 5 foreignAssets + 5 boxes exceed the 8-ref cap. Two trailing
  noops fix both.

Asset opt-ins are separate single-call groups: `[pmt → factory, appCall (optin)]`.
The library deduplicates them automatically (`EnsureOptins`).

## MBR + cost decomposition

For each claim with N populated asset slots and `algoAmount` ALGO bundled,
the creator's pmt is:

```
total = claim_fee
      + claimLockedAmount             // 100k + 13×28.5k + 2×50k = 470.5k µALGO
      + (100k + N × 100k)             // child funding, base + N opt-ins
      + algoAmount
```

`claim_fee` is admin-rotatable; the library reads it live before every
bulk run. Defaults to 200_000 µALGO (0.2 ALGO).

`claimLockedAmount` is refunded to the creator on settle (claim or
cancel). The child funding flows out to the claimee via close-remainder
on claim, or back to the creator on cancel.

Opt-ins are separately funded: `100k + 22.5k = 122.5k µALGO` per asset,
refunded on `closeOptin` when the asset's last live claim settles.

## Validation: what `PlanBulk` catches

- claimee missing / malformed / equal to creator;
- duplicate asset ids inside a single bundle;
- bundle with zero assets and zero ALGO;
- asset slot with id 0 or amount 0;
- more than 5 asset slots;
- deadline below the contract's 5-minute floor or above the 1-year ceiling;
- assets not yet opted-in on the factory (flagged for `EnsureOptins`);
- creator balance below the run's grand total + fee slack.

Everything that would cause a TEAL assertion failure at submit time
surfaces locally first.

## Compatibility

Targets the **post-audit (2026-05-21)** ClaimFactory contract — the
deployment with variable-sized child funding (so creators don't overpay
MBR for empty slots) and the strict group-position assert on
`createClaim`'s appCall.

`claim.Mainnet` is pinned to factory app id `3567433831`. For testnet
or private deployments use `WithFactoryAppID` to override.

## Testing

```bash
go test ./...
```

The library has unit tests for CSV parsing, spec validation, ABI
method loading, and the MBR formula. Network-touching tests are not
included by default — wire up an algokit localnet + a deployed factory
to test the on-chain paths.

## License

MIT — see [LICENSE](LICENSE).
