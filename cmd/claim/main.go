// Command claim is the CLI for the go-claim library. It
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
	"github.com/stein-f/go-claim/claim"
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
	root.PersistentFlags().Uint64Var(&flags.factoryAppID, "factory-app-id", 0, "Factory app id (required; deploy your own with `claim deploy`)")

	root.AddCommand(deployCmd(), planCmd(), createCmd(), optinCmd(), closeOptinCmd(),
		setFeeCmd(), setFeeRecipientCmd(), setAdminCmd())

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

There is no shared factory: deploy your own once, then pass its app id
to every command via --factory-app-id.

Typical flow:

  $ export CLAIM_MNEMONIC="word word word ..."
  $ claim deploy --network testnet                 # one-time: mint your factory
  $ claim --factory-app-id <id> plan --csv prizes.csv                  # dry-run + cost report
  $ claim --factory-app-id <id> create --csv prizes.csv --ensure-optins  # opt-in then create

CSV format: see go-claim's README, or run --help on the
subcommands below.`

func deployCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy a fresh ClaimFactory you own and print its app id",
		Long: `deploy compiles the embedded ClaimFactory contract and creates a new
instance on the selected network. The deploying account (from
CLAIM_MNEMONIC) becomes the factory's admin, fee recipient, and update
authority; the platform claim fee is seeded to its default.

The selected algod node must expose /v2/teal/compile.

Feed the printed app id back via --factory-app-id on every subsequent
command.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			acct, err := loadCreator()
			if err != nil {
				return err
			}
			net, err := resolveNetwork()
			if err != nil {
				return err
			}
			if !yes {
				fmt.Printf("Deploy a new ClaimFactory to %s as %s? [y/N] ", flags.network, acct.Address)
				var resp string
				fmt.Scanln(&resp)
				if !strings.EqualFold(resp, "y") {
					return errors.New("aborted")
				}
			}
			res, err := claim.DeployFactory(cmd.Context(),
				claim.WithNetwork(net),
				claim.WithCreator(acct),
			)
			if err != nil {
				return err
			}
			fmt.Printf("Deployed ClaimFactory.\n  app id:   %d\n  address:  %s\n  txid:     %s\n  round:    %d\n",
				res.FactoryAppID, res.FactoryAddress, res.TxID, res.ConfirmedRound)
			fmt.Printf("\nUse it: claim --factory-app-id %d <command>\n", res.FactoryAppID)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Skip the confirmation prompt")
	return cmd
}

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

func setFeeCmd() *cobra.Command {
	var fee uint64
	cmd := &cobra.Command{
		Use:   "set-fee",
		Short: "Set the factory's platform claim fee (admin only)",
		Long: `set-fee updates the µALGO every createClaim must pay on top of MBR.
Admin only: CLAIM_MNEMONIC must hold the factory's current admin key.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			txid, err := cli.SetClaimFee(cmd.Context(), fee)
			if err != nil {
				return err
			}
			fmt.Printf("Claim fee set to %d µALGO. txid=%s\n", fee, txid)
			return nil
		},
	}
	cmd.Flags().Uint64Var(&fee, "fee", 0, "New claim fee in µALGO (required; 0 = free)")
	_ = cmd.MarkFlagRequired("fee")
	return cmd
}

func setFeeRecipientCmd() *cobra.Command {
	var address string
	cmd := &cobra.Command{
		Use:   "set-fee-recipient",
		Short: "Set the account that collects platform fees (admin only)",
		Long: `set-fee-recipient updates the account that receives platform fees and
withdrawn balances. Admin only: CLAIM_MNEMONIC must hold the factory's
current admin key.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			txid, err := cli.SetFeeRecipient(cmd.Context(), address)
			if err != nil {
				return err
			}
			fmt.Printf("Fee recipient set to %s. txid=%s\n", address, txid)
			return nil
		},
	}
	cmd.Flags().StringVar(&address, "address", "", "New fee recipient address (required)")
	_ = cmd.MarkFlagRequired("address")
	return cmd
}

func setAdminCmd() *cobra.Command {
	var address string
	cmd := &cobra.Command{
		Use:   "set-admin",
		Short: "Transfer factory admin rights to a new account (admin only)",
		Long: `set-admin rotates the factory's admin key. Admin only: CLAIM_MNEMONIC
must hold the current admin key. After this succeeds the old key can no
longer call the set-* commands — make sure you control the new address.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := buildClient(cmd.Context())
			if err != nil {
				return err
			}
			txid, err := cli.SetAdmin(cmd.Context(), address)
			if err != nil {
				return err
			}
			fmt.Printf("Admin transferred to %s. txid=%s\n", address, txid)
			return nil
		},
	}
	cmd.Flags().StringVar(&address, "address", "", "New admin address (required)")
	_ = cmd.MarkFlagRequired("address")
	return cmd
}

// loadCreator derives the signing account from the CLAIM_MNEMONIC env var.
func loadCreator() (crypto.Account, error) {
	mnemo := os.Getenv("CLAIM_MNEMONIC")
	if mnemo == "" {
		return crypto.Account{}, errors.New("CLAIM_MNEMONIC env var is required (25 words)")
	}
	sk, err := mnemonic.ToPrivateKey(mnemo)
	if err != nil {
		return crypto.Account{}, fmt.Errorf("parse mnemonic: %w", err)
	}
	acct, err := crypto.AccountFromPrivateKey(sk)
	if err != nil {
		return crypto.Account{}, fmt.Errorf("derive account: %w", err)
	}
	return acct, nil
}

// resolveNetwork applies the --network preset plus any algod/factory
// overrides. Does not require a factory app id — deploy uses this before
// one exists.
func resolveNetwork() (claim.Network, error) {
	var net claim.Network
	switch strings.ToLower(flags.network) {
	case "mainnet":
		net = claim.Mainnet
	case "testnet":
		net = claim.Testnet
	case "localnet":
		net = claim.Localnet
	default:
		return claim.Network{}, fmt.Errorf("unknown network %q (mainnet/testnet/localnet)", flags.network)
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
	return net, nil
}

func buildClient(_ context.Context) (*claim.Client, error) {
	acct, err := loadCreator()
	if err != nil {
		return nil, err
	}
	net, err := resolveNetwork()
	if err != nil {
		return nil, err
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
