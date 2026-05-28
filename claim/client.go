// Package claim is a Go client library for the ComposableClaim factory
// on Algorand. It builds and submits the atomic transaction groups
// required to opt the factory into assets and to create per-recipient
// claims in bulk.
//
// # Quick start
//
//	acct, _ := crypto.AccountFromMnemonic(os.Getenv("MNEMONIC"))
//	cli, _ := claim.New(
//	    claim.WithNetwork(claim.Mainnet),
//	    claim.WithCreator(acct),
//	)
//
//	specs := []claim.ClaimSpec{{
//	    Claimee:    "RECIPIENT...",
//	    Assets:     []claim.BundleAsset{{AssetID: 1234, Amount: 1}},
//	    AlgoAmount: 0,
//	}}
//
//	plan, _ := cli.PlanBulk(ctx, specs)
//	if plan.HasBlockingIssues() {
//	    log.Fatalf("plan issues: %+v", plan.Issues)
//	}
//	results, _ := cli.BulkCreate(ctx, specs, claim.BulkOptions{EnsureOptins: true})
//
// # Transaction shape
//
// createClaim is an atomic group of (axfer_0..N → factory, pmt → factory,
// appCall, noop, noop) — the trailing noops pool opcode + reference budget
// for the contract's 5-slot loops and 10 pairwise duplicate-id checks.
// The library handles all of this; callers only supply ClaimSpecs.
//
// # Factory deployment
//
// The library does not ship a shared, hosted factory. Deploy your own
// with DeployFactory (or the CLI's `deploy` command), then pass its app
// id to WithFactoryAppID. The deployer becomes the factory's admin,
// fee_recipient, and update authority.
//
// # Compatibility
//
// Targets the post-audit (2026-05-21) ClaimFactory contract: variable
// child funding sized to populated slots + strict group-position assert
// on the appCall. The embedded ARC-32 / ARC-4 specs are what DeployFactory
// compiles and what the ABI calls are built against.
package claim

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/client/v2/algod"
	"github.com/algorand/go-algorand-sdk/v2/client/v2/common"
	"github.com/algorand/go-algorand-sdk/v2/crypto"
	"github.com/algorand/go-algorand-sdk/v2/transaction"
	"github.com/algorand/go-algorand-sdk/v2/types"
)

// Network names a deployment of the factory.
type Network struct {
	AlgodURL     string
	AlgodToken   string
	AlgodHeaders []*common.Header
	FactoryAppID uint64
}

// Mainnet points at a public mainnet algod endpoint. It ships without a
// FactoryAppID: there is no library-provided factory. Deploy your own
// with DeployFactory and set FactoryAppID via WithFactoryAppID.
var Mainnet = Network{
	AlgodURL: "https://mainnet-api.algonode.cloud",
}

// Testnet points at a public testnet algod endpoint. Set FactoryAppID via
// WithFactoryAppID to use a factory you deployed with DeployFactory.
var Testnet = Network{
	AlgodURL: "https://testnet-api.algonode.cloud",
}

// Localnet points at the default algokit localnet endpoint. Set
// FactoryAppID via WithFactoryAppID after deploying a factory locally
// (DeployFactory works against localnet too).
var Localnet = Network{
	AlgodURL:   "http://localhost:4001",
	AlgodToken: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
}

// Client is the top-level handle. Construct via New.
//
// Concurrency: a single Client is safe for serial use; do not share
// across goroutines submitting txns concurrently (each createClaim
// reads SuggestedParams independently, but the algod client and
// signer aren't documented as goroutine-safe in the Algorand SDK).
type Client struct {
	algod        *algod.Client
	factoryAppID uint64
	factoryAddr  types.Address
	creator      crypto.Account
	signer       transaction.TransactionSigner

	// confirmRounds is the timeout passed to ATC.Execute. Default 4.
	confirmRounds uint64
}

// Option configures a Client. Order doesn't matter; later options
// override earlier ones for the same field.
type Option func(*clientOptions) error

type clientOptions struct {
	algod         *algod.Client
	algodURL      string
	algodToken    string
	algodHeaders  []*common.Header
	factoryAppID  uint64
	creator       *crypto.Account
	signer        transaction.TransactionSigner
	confirmRounds uint64
}

// WithNetwork applies algod URL/token and factory app id from a Network.
// Use WithAlgod / WithFactoryAppID afterwards to override individual
// fields.
func WithNetwork(n Network) Option {
	return func(o *clientOptions) error {
		o.algodURL = n.AlgodURL
		o.algodToken = n.AlgodToken
		o.algodHeaders = n.AlgodHeaders
		if n.FactoryAppID != 0 {
			o.factoryAppID = n.FactoryAppID
		}
		return nil
	}
}

// WithAlgod injects a pre-built algod client. Skips the URL/token-based
// constructor. Useful when the caller already maintains a shared algod
// client across services.
func WithAlgod(c *algod.Client) Option {
	return func(o *clientOptions) error {
		if c == nil {
			return errors.New("WithAlgod: nil client")
		}
		o.algod = c
		return nil
	}
}

// WithAlgodURL overrides the algod endpoint URL and token.
func WithAlgodURL(url, token string, headers ...*common.Header) Option {
	return func(o *clientOptions) error {
		o.algodURL = url
		o.algodToken = token
		o.algodHeaders = headers
		return nil
	}
}

// WithFactoryAppID overrides the factory app id. Required for private
// deployments (Testnet / Localnet ship with FactoryAppID = 0).
func WithFactoryAppID(id uint64) Option {
	return func(o *clientOptions) error {
		o.factoryAppID = id
		return nil
	}
}

// WithCreator sets the creating account. The account's address becomes
// the recorded `creator` on every claim and pays platform fees + MBR.
func WithCreator(acct crypto.Account) Option {
	return func(o *clientOptions) error {
		o.creator = &acct
		o.signer = transaction.BasicAccountTransactionSigner{Account: acct}
		return nil
	}
}

// WithSigner overrides the signer used for txn signing. By default
// WithCreator installs a BasicAccountTransactionSigner; use this option
// to plug in a KMD / multisig / paymaster signer instead.
func WithSigner(s transaction.TransactionSigner) Option {
	return func(o *clientOptions) error {
		o.signer = s
		return nil
	}
}

// WithConfirmRounds overrides the rounds-to-wait for ATC.Execute.
// Default is 4 (matches the SDK's typical short-confirmation default).
func WithConfirmRounds(rounds uint64) Option {
	return func(o *clientOptions) error {
		o.confirmRounds = rounds
		return nil
	}
}

// New constructs a Client. WithNetwork (or WithAlgodURL) and WithCreator
// are the minimum required options; everything else has defaults.
func New(opts ...Option) (*Client, error) {
	o := clientOptions{confirmRounds: 4}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			return nil, err
		}
	}

	if o.creator == nil {
		return nil, errors.New("claim.New: WithCreator is required")
	}
	if o.signer == nil {
		return nil, errors.New("claim.New: signer not set (use WithCreator or WithSigner)")
	}
	if o.factoryAppID == 0 {
		return nil, errors.New("claim.New: factory app id not set (use WithNetwork or WithFactoryAppID)")
	}

	algod := o.algod
	if algod == nil {
		if o.algodURL == "" {
			return nil, errors.New("claim.New: algod not configured (use WithNetwork, WithAlgodURL, or WithAlgod)")
		}
		var err error
		algod, err = newAlgodClient(o.algodURL, o.algodToken, o.algodHeaders)
		if err != nil {
			return nil, fmt.Errorf("algod client: %w", err)
		}
	}

	return &Client{
		algod:         algod,
		factoryAppID:  o.factoryAppID,
		factoryAddr:   crypto.GetApplicationAddress(o.factoryAppID),
		creator:       *o.creator,
		signer:        o.signer,
		confirmRounds: o.confirmRounds,
	}, nil
}

// FactoryAppID returns the configured factory app id.
func (c *Client) FactoryAppID() uint64 { return c.factoryAppID }

// FactoryAddress returns the on-chain account address of the factory.
func (c *Client) FactoryAddress() string { return c.factoryAddr.String() }

// CreatorAddress returns the configured creating account address.
func (c *Client) CreatorAddress() string { return c.creator.Address.String() }

// FetchFactoryConfig reads admin, fee_recipient, and claim_fee from the
// factory's global state. Call once per bulk run and stamp the result
// into create calls — the platform fee is admin-rotatable and a stale
// value would silently underpay and revert.
func (c *Client) FetchFactoryConfig(ctx context.Context) (FactoryConfig, error) {
	info, err := c.algod.GetApplicationByID(c.factoryAppID).Do(ctx)
	if err != nil {
		return FactoryConfig{}, fmt.Errorf("get application %d: %w", c.factoryAppID, err)
	}
	cfg := FactoryConfig{ClaimFee: PlatformFeeDefault}
	for _, kv := range info.Params.GlobalState {
		raw, err := base64.StdEncoding.DecodeString(kv.Key)
		if err != nil {
			continue
		}
		switch string(raw) {
		case "admin":
			cfg.Admin = decodeAddressValue(kv.Value.Bytes)
		case "fee_recipient":
			cfg.FeeRecipient = decodeAddressValue(kv.Value.Bytes)
		case "claim_fee":
			cfg.ClaimFee = kv.Value.Uint
		}
	}
	return cfg, nil
}

func decodeAddressValue(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != 32 {
		return ""
	}
	var a types.Address
	copy(a[:], raw)
	return a.String()
}

// newAlgodClient is split out so the algod constructor is the only
// place that has to deal with the SDK's variadic header signature.
func newAlgodClient(url, token string, headers []*common.Header) (*algod.Client, error) {
	hdrs := make([]*common.Header, 0, len(headers))
	hdrs = append(hdrs, headers...)
	return algod.MakeClientWithHeaders(url, token, hdrs)
}
