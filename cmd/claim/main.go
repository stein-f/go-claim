// Command claim is the CLI for the go-composable-claim library. It
// reads claims from a CSV (one per row) and creates them on chain via
// the ComposableClaim factory.
//
// Authentication: the CLI reads a 25-word Algorand mnemonic from the
// CLAIM_MNEMONIC environment variable. KMD / Ledger / multisig are not
// supported by the CLI (use the library directly for those).
//
// Quick reference:
//
//	claim plan --csv prizes.csv
//	claim create --csv prizes.csv --ensure-optins
//	claim optin --asset 1234
//	claim close-optin --asset 1234
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/algorand/go-algorand-sdk/v2/crypto"
	"github.com/algorand/go-algorand-sdk/v2/mnemonic"
	"github.com/spf13/cobra"
	"github.com/steinfletcher/go-composable-claim/claim"
)

// rootFlags are CLI-global. Subcommands access via the singleton.
type rootFlags struct {
	network      string
	algodURL     string
	algodToken   string
	factoryAppID uint64
}

var flags rootFlags

func main() {
	root := &cobra.Command{
		Use:   "claim",
		Short: "Bulk-create ComposableClaim claims from CSV",
		Long:  rootHelp,
	}
	root.PersistentFlags().StringVar(&flags.network, "network", "mainnet", "Network preset: mainnet, testnet, localnet")
	root.PersistentFlags().StringVar(&flags.algodURL, "algod-url", "", "Override algod URL")
	root.PersistentFlags().StringVar(&flags.algodToken, "algod-token", "", "Algod API token (some nodes require)")
	root.PersistentFlags().Uint64Var(&flags.factoryAppID, "factory-app-id", 0, "Override factory app id (required for testnet/localnet)")

	root.AddCommand(planCmd(), createCmd(), optinCmd(), closeOptinCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const rootHelp = `claim manages ComposableClaim claims at scale.

It builds the atomic transaction groups required to opt the factory
into assets and create per-recipient claims, reading inputs from a
CSV. All txns are signed locally from the mnemonic supplied via the
CLAIM_MNEMONIC environment variable.

Typical flow:

  $ export CLAIM_MNEMONIC="word word word ..."
  $ claim plan --csv prizes.csv                  # dry-run + cost report
  $ claim create --csv prizes.csv --ensure-optins  # opt-in then create

CSV format: see go-composable-claim's README, or run --help on the
subcommands below.`

func planCmd() *cobra.Command {
	var csvPath string
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Dry-run a CSV: validate, opt-in check, cost estimate",
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			specs, err := claim.ReadCSVFile(csvPath)
			if err != nil {
				return fmt.Errorf("read csv: %w", err)
			}
			plan, err := cli.PlanBulk(cmd.Context(), specs)
			if err != nil {
				return err
			}
			printPlan(plan)
			if plan.HasBlockingIssues() {
				return errors.New("plan has blocking issues — resolve before running create")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&csvPath, "csv", "", "Path to claims CSV (required)")
	_ = cmd.MarkFlagRequired("csv")
	return cmd
}

func createCmd() *cobra.Command {
	var csvPath string
	var ensureOptins, stopOnError, dryRun, yes bool
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create claims from a CSV",
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			specs, err := claim.ReadCSVFile(csvPath)
			if err != nil {
				return fmt.Errorf("read csv: %w", err)
			}
			plan, err := cli.PlanBulk(cmd.Context(), specs)
			if err != nil {
				return err
			}
			printPlan(plan)
			if plan.HasBlockingIssues() {
				return errors.New("plan has blocking issues — refusing to submit")
			}
			if !yes && !dryRun {
				fmt.Printf("\nAbout to create %d claims. Continue? [y/N] ", len(specs))
				var resp string
				fmt.Scanln(&resp)
				if !strings.EqualFold(resp, "y") {
					return errors.New("aborted")
				}
			}

			start := time.Now()
			results, runErr := cli.BulkCreate(cmd.Context(), specs, claim.BulkOptions{
				EnsureOptins: ensureOptins,
				StopOnError:  stopOnError,
				DryRun:       dryRun,
				OnResult: func(i, n int, r claim.Result) {
					status := "ok"
					detail := fmt.Sprintf("app=%d", r.ChildAppID)
					if r.Err != nil {
						status = "FAIL"
						detail = r.Err.Error()
					}
					fmt.Printf("[%d/%d] %s claimee=%s %s\n", i+1, n, status, r.Spec.Claimee, detail)
				},
			})
			fmt.Printf("\nDone in %s. %d/%d succeeded.\n", time.Since(start).Round(time.Second),
				len(results)-errorsIn(results), len(results))
			return runErr
		},
	}
	cmd.Flags().StringVar(&csvPath, "csv", "", "Path to claims CSV (required)")
	cmd.Flags().BoolVar(&ensureOptins, "ensure-optins", false, "Opt the factory into every referenced asset before creating")
	cmd.Flags().BoolVar(&stopOnError, "stop-on-error", false, "Halt on first failed claim instead of continuing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Validate + cost-estimate without sending txns")
	cmd.Flags().BoolVar(&yes, "yes", false, "Skip the confirmation prompt")
	_ = cmd.MarkFlagRequired("csv")
	return cmd
}

func optinCmd() *cobra.Command {
	var assetID uint64
	cmd := &cobra.Command{
		Use:   "optin",
		Short: "Opt the factory into a single asset",
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			txid, err := cli.Optin(cmd.Context(), assetID)
			if err != nil {
				return err
			}
			if txid == "" {
				fmt.Printf("Already opted in to asset %d.\n", assetID)
				return nil
			}
			fmt.Printf("Opted in. txid=%s\n", txid)
			return nil
		},
	}
	cmd.Flags().Uint64Var(&assetID, "asset", 0, "Asset id (required)")
	_ = cmd.MarkFlagRequired("asset")
	return cmd
}

func closeOptinCmd() *cobra.Command {
	var assetID uint64
	cmd := &cobra.Command{
		Use:   "close-optin",
		Short: "Tear down the factory's opt-in for an asset (refunds MBR to recorded payer)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			txid, err := cli.CloseOptin(cmd.Context(), assetID)
			if err != nil {
				return err
			}
			fmt.Printf("Closed. txid=%s\n", txid)
			return nil
		},
	}
	cmd.Flags().Uint64Var(&assetID, "asset", 0, "Asset id (required)")
	_ = cmd.MarkFlagRequired("asset")
	return cmd
}

func buildClient(_ context.Context) (*claim.Client, error) {
	mnemo := os.Getenv("CLAIM_MNEMONIC")
	if mnemo == "" {
		return nil, errors.New("CLAIM_MNEMONIC env var is required (25 words)")
	}
	sk, err := mnemonic.ToPrivateKey(mnemo)
	if err != nil {
		return nil, fmt.Errorf("parse mnemonic: %w", err)
	}
	acct, err := crypto.AccountFromPrivateKey(sk)
	if err != nil {
		return nil, fmt.Errorf("derive account: %w", err)
	}

	var net claim.Network
	switch strings.ToLower(flags.network) {
	case "mainnet":
		net = claim.Mainnet
	case "testnet":
		net = claim.Testnet
	case "localnet":
		net = claim.Localnet
	default:
		return nil, fmt.Errorf("unknown network %q (mainnet/testnet/localnet)", flags.network)
	}
	if flags.algodURL != "" {
		net.AlgodURL = flags.algodURL
	}
	if flags.algodToken != "" {
		net.AlgodToken = flags.algodToken
	}
	if flags.factoryAppID != 0 {
		net.FactoryAppID = flags.factoryAppID
	}

	return claim.New(
		claim.WithNetwork(net),
		claim.WithCreator(acct),
	)
}

func errorsIn(rs []claim.Result) int {
	n := 0
	for _, r := range rs {
		if r.Err != nil {
			n++
		}
	}
	return n
}

func printPlan(p claim.Plan) {
	fmt.Printf("Plan: %d claims\n", len(p.Items))
	fmt.Printf("  platform fees:   %12d µALGO\n", p.TotalPlatformFee)
	fmt.Printf("  locked MBR:      %12d µALGO  (refunded on settle)\n", p.TotalLockedMBR)
	fmt.Printf("  child funding:   %12d µALGO  (refunded on settle)\n", p.TotalChildFund)
	fmt.Printf("  ALGO bundled:    %12d µALGO  (flows to claimees on claim)\n", p.TotalAlgoBundle)
	fmt.Printf("  GRAND TOTAL:     %12d µALGO  (%.3f ALGO)\n", p.GrandTotal, float64(p.GrandTotal)/1e6)

	if len(p.UnoptedInAssets) > 0 {
		fmt.Printf("\n%d assets not yet opted-in on factory:\n", len(p.UnoptedInAssets))
		for _, id := range p.UnoptedInAssets {
			fmt.Printf("  - %d  (run `claim optin --asset %d` or use --ensure-optins)\n", id, id)
		}
	}

	errs, warns := 0, 0
	for _, it := range p.Items {
		for _, is := range it.Issues {
			if is.Severity == claim.SeverityError {
				errs++
			} else {
				warns++
			}
		}
	}
	for _, is := range p.Issues {
		if is.Severity == claim.SeverityError {
			errs++
		} else {
			warns++
		}
	}
	if errs == 0 && warns == 0 {
		fmt.Println("\nNo issues.")
		return
	}
	fmt.Printf("\n%d errors, %d warnings:\n", errs, warns)
	for _, is := range p.Issues {
		fmt.Printf("  [%s] %s: %s\n", is.Severity, is.Code, is.Message)
	}
	for _, it := range p.Items {
		for _, is := range it.Issues {
			fmt.Printf("  row %d [%s] %s: %s\n", is.Index, is.Severity, is.Code, is.Message)
		}
	}
}
