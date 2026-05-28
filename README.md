# go-claim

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
go get github.com/stein-f/go-claim/claim
```

CLI:

```bash
go install github.com/stein-f/go-claim/cmd/claim@latest
```

## Deploy your own factory

There is no shared, library-hosted factory. You deploy your own once, and
every claim you create runs through it. The deploying account becomes the
factory's admin, fee recipient, and update authority; the platform claim
fee is seeded to its default (0.2 ALGO) and is yours to keep or zero out
via `setClaimFee`.

```go
dep, err := claim.DeployFactory(context.Background(),
    claim.WithNetwork(claim.Testnet),
    claim.WithCreator(acct),
)
if err != nil {
    log.Fatal(err)
}
log.Printf("factory app id: %d", dep.FactoryAppID)
```

CLI:

```bash
claim deploy --network testnet
# → prints the new app id; pass it to every later command via --factory-app-id
```

The algod node you target must expose `/v2/teal/compile` (the public
algonode endpoints do). Keep the printed app id — it's the input to
`WithFactoryAppID` everywhere below.

### Managing your factory

As the deploying account (the factory admin) you can rotate the fee, the
fee recipient, and the admin key at any time — from the library:

```go
cli.SetClaimFee(ctx, 500_000)          // 0.5 ALGO per claim (0 = free)
cli.SetFeeRecipient(ctx, "TREASURY...")
cli.SetAdmin(ctx, "NEW_ADMIN...")      // hands off admin rights
```

or the CLI:

```bash
claim --factory-app-id <id> set-fee --fee 500000
claim --factory-app-id <id> set-fee-recipient --address TREASURY...
claim --factory-app-id <id> set-admin --address NEW_ADMIN...
```

These calls revert unless `CLAIM_MNEMONIC` holds the factory's current
admin key. After `set-admin` the old key can no longer manage the factory.

## Quick start (library)

```go
package main

import (
    "context"
    "log"
    "os"

    "github.com/algorand/go-algorand-sdk/v2/crypto"
    "github.com/algorand/go-algorand-sdk/v2/mnemonic"
    "github.com/stein-f/go-claim/claim"
)

func main() {
    sk, _ := mnemonic.ToPrivateKey(os.Getenv("CLAIM_MNEMONIC"))
    acct, _ := crypto.AccountFromPrivateKey(sk)

    cli, err := claim.New(
        claim.WithNetwork(claim.Mainnet),
        claim.WithFactoryAppID(yourFactoryAppID), // from claim.DeployFactory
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

# One-time: deploy a factory you own. Prints an app id.
claim deploy --network mainnet

# Dry-run: validate + estimate cost; reports any rows that would revert.
claim --factory-app-id <id> plan --csv prizes.csv

# Create claims, opting the factory into any new assets first.
claim --factory-app-id <id> create --csv prizes.csv --ensure-optins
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
`createClaim`'s appCall. The embedded ARC-32 / ARC-4 specs are what
`DeployFactory` compiles and what the ABI calls are built against.

The library ships no canonical factory app id. `claim.Mainnet`,
`claim.Testnet`, and `claim.Localnet` carry only algod endpoints; set the
factory via `WithFactoryAppID` (or `--factory-app-id`) using the app id
`DeployFactory` returns.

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
