package fin

import (
	"context"
	"fmt"
	"strings"

	"github.com/kilianc/fin/internal/ui"
)

// commandSpec describes one command for dispatch and for help.
type commandSpec struct {
	name     string
	usage    string
	summary  string
	detail   string
	examples []string
	group    string
	hidden   bool
	run      func(a *App) command
}

const (
	groupStart = "Get started"
	groupRead  = "Read your data"
	groupLinks = "Manage connections"
	groupMore  = "Experimental"
)

var commands = []commandSpec{
	{
		name: "init", usage: "fin init [--copy]", group: groupStart,
		summary: "Show setup status, the next step, and a prompt for your AI agent",
		detail: `Checks what is done (Plaid keys, environment, connections) and prints a
prompt you can paste into an AI agent that can use your browser. The agent
signs you up for Plaid and its free Trial plan; you only set passwords, accept
terms and paste your secret.

Flags:
  --copy   also copy the agent prompt to the clipboard`,
		examples: []string{"fin init", "fin init --copy"},
		run:      func(a *App) command { return a.cmdInit },
	},
	{
		name: "env", usage: "fin env [sandbox|production]", group: groupStart,
		summary: "Show or switch the Plaid environment",
		detail: `With no argument, shows the current environment and where it came from.
With one, saves it for every later command. The default is sandbox, Plaid's
test environment with fake banks. PLAID_ENV overrides the saved choice for a
single command or shell.`,
		examples: []string{"fin env", "fin env production"},
		run:      func(a *App) command { return a.cmdEnv },
	},
	{
		name: "epoch", usage: "fin epoch [YYYY-MM-DD|none]", group: groupStart,
		summary: "Show or set the first day of the finances fin reports on",
		detail: `The epoch is when your finances, as you want them reported, begin: when a
household started sharing money, say. fin sheet writes transactions and retailer
items from that day on, retailers read back to a week before it, and
fin sql can read it from the settings table. Nothing older is deleted; it
stays in the database as history. With no argument, shows it; none clears it.`,
		examples: []string{"fin epoch", "fin epoch 2025-05-01",
			"fin sql \"select sum(amount) from transactions where date >= (select value::date from settings where key = 'epoch')\""},
		run: func(a *App) command { return a.cmdEpoch },
	},
	{
		name: "setup", usage: "fin setup [--from-plaid]", group: groupStart,
		summary: "Save your Plaid keys in the macOS Keychain",
		detail: `Asks for your Plaid client ID and the secret for the current environment
(the secret is hidden as you paste it), checks them with Plaid, and saves both
in the macOS Keychain. Needs a terminal; an agent should ask you to run it.
Find the keys at https://dashboard.plaid.com/developers/keys.

With --from-plaid, nothing is pasted: sign in with Plaid's own CLI
(plaid login, and plaid keys fetch once production is approved), and fin
copies the keys it fetched into the Keychain. No terminal needed.

Flags:
  --from-plaid   import the keys from Plaid's CLI config instead of asking`,
		examples: []string{"fin env production && fin setup", "plaid login && fin setup --from-plaid"},
		run:      func(a *App) command { return a.cmdSetup },
	},
	{
		name: "institutions", usage: "fin institutions <name>", group: groupLinks,
		summary: "Check whether Plaid supports a bank or brokerage",
		detail: `Searches Plaid's institution list. "Bank" means transactions are supported,
"brokerage" means investments are. fin link handles both; use
fin link brokerage only for an institution that is brokerage-only.
Check before linking: every connection uses one of your 10 slots for good.`,
		examples: []string{"fin institutions citi", "fin institutions \"charles schwab\""},
		run:      func(a *App) command { return a.cmdInstitutions },
	},
	{
		name: "link", usage: "fin link [brokerage] [--open] [--yes] [--timeout 30m]", group: groupLinks,
		summary: "Connect a new institution through Plaid Link",
		detail: `Prints a Plaid Link URL, waits while you pick the institution and sign in
in the browser, then saves the connection under a short name such as "chase".
It asks for transactions (24 months of history) and investments, and gets
whichever the institution supports, so one command covers banks, cards and
brokerages. Plaid Link only lists institutions that support transactions;
for the rare brokerage-only institution, use fin link brokerage.

In production each link permanently uses one of 10 slots, so fin asks first.
Without a terminal it stops with CONFIRMATION_REQUIRED unless --yes is given.

Flags:
  --open          open the Link URL in your default browser
  --yes           skip the slot confirmation (agents: only after the user agreed)
  --timeout DUR   how long to wait for Link (default 30m)`,
		examples: []string{"fin link --open", "fin link brokerage --open"},
		run:      func(a *App) command { return a.cmdLink },
	},
	{
		name: "reconnect", usage: "fin reconnect <item> [--add investments|transactions] [--open]", group: groupLinks,
		summary: "Sign in again, or add a product to a connection",
		detail: `Opens Plaid Link in update mode for an existing connection. Use it when
fin items shows "needs reconnect", before consent expires (about once a year),
or with --add to grant transactions or investments to a connection that lacks
them. The connection keeps its name, history and slot.

Flags:
  --add PRODUCT   also grant investments or transactions
  --open          open the Link URL in your default browser
  --timeout DUR   how long to wait for Link (default 30m)`,
		examples: []string{"fin reconnect chase --open", "fin reconnect fidelity --add investments --open"},
		run:      func(a *App) command { return a.cmdReconnect },
	},
	{
		name: "items", usage: "fin items", group: groupLinks,
		summary: "List connections with health, consent expiry and slots used",
		detail: `Health is ok, needs reconnect (run the action shown), error, or unknown.
Consent expiry is when the bank's permission runs out; reconnect before then.`,
		examples: []string{"fin items"},
		run:      func(a *App) command { return a.cmdItems },
	},
	{
		name: "unlink", usage: "fin unlink <item> [--yes]", group: groupLinks,
		summary: "End a connection and forget its data",
		detail: `Removes the connection at Plaid, deletes its access token from the Keychain,
and deletes its accounts and transactions from the local file. It cannot be
undone, and the slot stays used: Plaid's limit counts every connection ever
made. To add accounts to a connection or sign in again, use fin reconnect.

Flags:
  --yes   skip the confirmation (agents: only after the user agreed)`,
		examples: []string{"fin unlink chase-2"},
		run:      func(a *App) command { return a.cmdUnlink },
	},
	{
		name: "accounts", usage: "fin accounts [--live]", group: groupRead,
		summary: "Balances for every account",
		detail: `Balances come from Plaid's daily refresh.

Flags:
  --live   ask each institution right now (slower, billed per call by Plaid)`,
		examples: []string{"fin accounts", "fin accounts --json | jq '.accounts[].balances.current'"},
		run:      func(a *App) command { return a.cmdAccounts },
	},
	{
		name: "transactions", usage: "fin transactions --since DATE [--until DATE] [--account X]", group: groupRead,
		summary: "Transactions across bank and card accounts, newest first",
		detail: `Syncs new and changed transactions into the local database (see fin sync),
then reads the range from it. In JSON, amounts use Plaid's sign:
positive is money out, negative is money in. The table flips that to read
naturally (negative = spent).

Flags:
  --since DATE    first day, YYYY-MM-DD (required)
  --until DATE    last day, YYYY-MM-DD (default today)
  --account X     an account ID, last four digits, or account name`,
		examples: []string{"fin transactions --since 2026-09-01", "fin transactions --since 2026-01-01 --account 4242 --json"},
		run:      func(a *App) command { return a.cmdTransactions },
	},
	{
		name: "sync", usage: "fin sync", group: groupRead,
		summary: "Pull new and changed transactions into the local database",
		detail: `Asks Plaid only for what changed since the last sync, and writes it to a
DuckDB file in ~/.local/share/fin (one per environment, readable only by you).
The first sync of a connection pulls its full history, up to 24 months.
fin transactions syncs too, so run this before fin sql.`,
		examples: []string{"fin sync", "fin sync && fin sql \"select count(*) from transactions\""},
		run:      func(a *App) command { return a.cmdSync },
	},
	{
		name: "sql", usage: "fin sql \"<query>\"", group: groupRead,
		summary: "Query the local database with DuckDB SQL",
		detail: `Runs one read-only query against the data saved by fin sync. It cannot
change the database or read or write any other file. JSON output has
"columns", "rows" (one object per row) and "synced" (when each connection
was last synced).

Tables:
  transactions  transaction_id, item_id, account_id, date, authorized_date,
                name, merchant_name, amount, iso_currency_code, pending,
                category, category_detailed, payment_channel
  accounts      account_id, item_id, name, official_name, mask, type, subtype,
                current, available, limit, iso_currency_code, updated_at
  items         item_id, item, institution, cursor, status, last_sync
  settings      key, value: the epoch set with fin epoch, under 'epoch'
  balances      date, account_id, item_id, current, available, limit,
                iso_currency_code: one per account per day synced
  holdings      date, item_id, account_id, security_id, quantity, price,
                price_as_of, value, cost_basis, iso_currency_code, tax_lots:
                one snapshot per connection per day synced
  investment_transactions  investment_transaction_id, item_id, account_id,
                security_id, date, name, type, subtype, quantity, price,
                amount, fees, iso_currency_code, source (plaid or
                robinhood): every source with overlaps resolved; a view
  plaid_investment_transactions  what Plaid sent, every row kept, plus
                first_seen, last_seen and removed_at (set when Plaid stops
                sending a row)
  robinhood_activity  every imported report row: Robinhood's text
                (description, trans_code, quantity_text, price_text,
                amount_text, process_date, settle_date) and fin's reading
  robinhood_reports   report_id, account_id, file, rows, first_date,
                last_date: each report imported
  investment_matches  plaid_id, account_id, date, name, amount, reason,
                report_id, robinhood_key: the Plaid rows a Robinhood report
                speaks for, left out of investment_transactions
  securities    security_id, ticker, name, type, is_cash_equivalent,
                close_price, iso_currency_code, updated_at

With a retailer connected (fin amazon or fin costco), also:
  retailer_items      every item bought: retailer, account, item, product,
                      order_id, line, date, title, quantity (can be
                      fractional), cost (with its
                      share of tax, shipping and discounts), transaction_id
                      (a bank transaction that paid for the order), category,
                      category_detailed, category_source (item, product, none)
  item_categories     retailer, item, category, category_detailed, set_at
  product_categories  retailer, product, category, category_detailed, set_at
  retailer_accounts   retailer, account, last_sync, status, limited_until
and the retailer's own tables (fin help amazon, fin help costco):
  costco_receipts     warehouse, gas and car wash receipts, raw JSON kept
  costco_items        receipt lines, item numbers, amounts and costs
  costco_tenders      each payment on a receipt
  costco_orders       costco.com orders, raw JSON kept
  costco_order_items  order lines; costco_order_payments each payment
  costco_matches      each payment matched to a bank transaction

Amounts use Plaid's sign: positive is money out, negative is money in.`,
		examples: []string{
			"fin sql \"select category, sum(amount) from transactions where amount > 0 group by all order by 2 desc\"",
			"fin sql \"select a.name, t.date, t.merchant_name, t.amount from transactions t join accounts a using (account_id) limit 20\"",
		},
		run: func(a *App) command { return a.cmdSQL },
	},
	{
		name: "ui", usage: "fin ui", group: groupRead,
		summary: "Open your accounts, spending and portfolio as pages in your browser",
		detail: `fin accounts, transactions, holdings and sql take --ui: fin serves the
same data as a page on this Mac and opens it in your browser, instead of a
table.

  fin ui                      the overview
  fin accounts --ui           net worth and every account
  fin transactions --ui       spending, pace, every day, items
  fin holdings --ui           allocation, positions, gains
  fin sql "<query>" --ui      your query, charted

The page keeps the command's own flags; fin transactions --ui without
--since shows this month so far. --ui cannot be combined with --json or
--table.

The pages read the local database as of the last sync (fin sync refreshes
it) from a server bound to 127.0.0.1, on a random port, with a random token
in the URL. Nothing is uploaded, and the pages load nothing from the
internet. Press Ctrl-C to stop it.

Without a terminal, fin prints {"url": ...} as one line of JSON and keeps
serving until it is interrupted: an agent should start it in the
background, or ask you to run it.`,
		examples: []string{"fin ui", "fin transactions --since 2026-10-01 --ui",
			"fin sql \"select category, sum(amount) from transactions group by 1\" --ui"},
	},
	{
		name: "update", usage: "fin update [--check]", group: groupStart,
		summary: "Update fin to the latest release",
		detail: `Downloads the latest release from GitHub, checks it against the release's
SHA256SUMS, makes sure it runs, and only then puts it in place of this fin.
With --check, only says whether a newer release exists. fin never updates on
its own: fin init, fin help and fin version say when a newer release is out
(they ask GitHub at most once a day; FIN_NO_UPDATE_CHECK=1 turns that off).
A fin built from source, or installed with go install, is left alone.`,
		examples: []string{"fin update --check", "fin update"},
		run:      func(a *App) command { return a.cmdUpdate },
	},
	{
		name: "paths", usage: "fin paths [database]", group: groupRead,
		summary: "Show where fin keeps its state and local database",
		detail: `Lists the state file, the DuckDB file for the current environment, and the
Keychain service. With database, prints only the database path, for scripts.
FIN_CONFIG_DIR and FIN_DATA_DIR move them.`,
		examples: []string{"fin paths", "duckdb \"$(fin paths database)\""},
		run:      func(a *App) command { return a.cmdPaths },
	},
	{
		name: "holdings", usage: "fin holdings [--account X]", group: groupRead,
		summary: "Investment positions with cost basis and tax lots",
		detail: `Syncs first, then shows each connection's latest positions from the local
file. fin sync keeps one snapshot per day in the holdings table, so fin sql
can show how positions and their value changed. Tax lots appear when the
brokerage reports them; otherwise the list is empty.

Flags:
  --account X     an account ID, last four digits, or account name`,
		examples: []string{"fin holdings", "fin holdings --json"},
		run:      func(a *App) command { return a.cmdHoldings },
	},
	{
		name: "investments", usage: "fin investments --since DATE [--until DATE] [--account X]", group: groupRead,
		summary: "Buys, sells, dividends and fees, newest first",
		detail: `Syncs first, then reads the local file. The first sync reads 24 months
back, as far as Plaid goes; later ones read again from 30 days before the
newest stored trade, for trades a brokerage posts or corrects late.

Coins sent to a crypto account from outside, such as a miner's payouts, come
from Plaid as cash with the coin only in the name ("Deposit of 0.0121 BTC
totaling $775.99"); fin fills in their security, quantity and price, and
keeps Plaid's type, subtype and amount.

Flags:
  --since DATE    first day, YYYY-MM-DD (required)
  --until DATE    last day, YYYY-MM-DD (default today)
  --account X     an account ID, last four digits, or account name`,
		examples: []string{"fin investments --since 2026-01-01"},
		run:      func(a *App) command { return a.cmdInvestments },
	},
	{
		name: "import", usage: "fin import robinhood --account X FILE...", group: groupRead,
		summary: "Bring in investment history older than Plaid keeps",
		detail: `Reads Robinhood's account activity reports (Account → Reports and
statements → Reports, one CSV per account) into the investment
transactions of a Robinhood account fin already syncs. Every row is kept in
robinhood_activity, and importing a report again adds only rows fin lacks.

A report is the fuller record: one row per fill, and the payouts Plaid
leaves out (Gold boosts, crypto bonuses, stock lending). So for the dates a
report's rows span, investment_transactions reads the report; Plaid's rows
on those dates stay in plaid_investment_transactions, listed with the reason
in investment_matches. The reports do not include Robinhood Crypto.

Flags:
  --account X     the account: "individual", "joint", "roth", its last four
                  digits, or its ID`,
		examples: []string{"fin import robinhood --account roth ~/Downloads/roth.csv"},
		run:      func(a *App) command { return a.cmdImport },
	},
	{
		name: "sheet", usage: "fin sheet [--open] [--new] [--login]", group: groupRead,
		summary: "Keep a Google Sheet with your transactions and balances",
		detail: `Syncs, then writes every stored transaction and account to a spreadsheet
named "fin" in your Google Drive. The first run signs in to Google in your
browser; fin asks only to create files and to edit the ones it created, so it
cannot see anything else in your Drive. The login is kept in the Keychain.

fin owns the Transactions and Accounts tabs and rewrites them on every run.
Add your own tabs for charts and formulas; fin leaves them alone. Amounts use
Plaid's sign: positive is money out, negative is money in.

Flags:
  --open    open the spreadsheet afterwards
  --new     start a new spreadsheet (the old one stays in your Drive)
  --login   sign in to Google again`,
		examples: []string{"fin sheet", "fin sheet --open"},
		run:      func(a *App) command { return a.cmdSheet },
	},
	{
		name: "amazon", usage: "fin amazon [login|sync|categorize|logout|profiles]", group: groupMore,
		summary: "Itemize Amazon orders so their items can be categorized",
		detail: `Experimental. Matches each Amazon charge on your cards to the order it paid
for and the items in it, each with its share of tax and shipping, so the
items in one big charge can each get a category. It reads your amazon.com payments and order pages with
the sign-in your Chrome already has. Amazon offers no API for this: it uses
the website's own endpoints, which Amazon's Conditions of Use do not allow
and which can change or stop working at any time. US amazon.com only.

  fin amazon                     connected accounts, orders, items, matches
  fin amazon login <name>        copy the sign-in from a Chrome profile, then
                                 read every payment and order (minutes the
                                 first time); macOS asks once to allow
                                 "Chrome Safe Storage"
      --profile P                the Chrome profile, by directory or name
      --no-sync                  connect without reading anything yet
  fin amazon sync [name]         read new payments and orders; fin sync does
      --full                     this too. --full re-reads every payment
      --order ID                 read just this order's page again, say after
                                 a return; repeatable, reads no payments
  fin amazon categorize          items without a category
      --all                      every item
      --set ITEM CATEGORY [DETAILED] [--product]
                                 save a category; --product reuses it for
                                 later purchases of the same product. With
                                 no ITEM, reads a JSON list on stdin:
                                 [{"item", "category", "detailed", "product"}]
  fin amazon logout <name>       forget the sign-in and everything read
  fin amazon profiles            Chrome profiles and which are signed in

fin amazon reads back to a week before the epoch set with fin epoch, or
without one, to a week before your oldest bank transaction. It asks Amazon
for one page every few seconds, so the first sync takes a few minutes. If
Amazon says it is getting too many requests, fin stops, keeps what it read,
and leaves Amazon alone for two hours (AMAZON_RATE_LIMITED, with retry_at);
the next sync after that goes on where it stopped.

Categories are Plaid's (FOOD_AND_DRINK, HOME_IMPROVEMENT, …) so they total
up with bank transactions. In fin sql:

  amazon_payments  each charge or refund once, with its order IDs; a view
  amazon_payment_rows      every row Amazon listed, kept as it was, plus page
                   (api or classic: Amazon has two payments pages) and
                   removed_at (set when that page stops listing a row)
  amazon_payment_overlaps  classic_key, api_key: rows of the two pages that
                   are one payment; amazon_payments keeps the api one
  amazon_orders    order totals: items_subtotal, shipping, discounts, tax,
                   gift_card, paid, refund_total, card_last4
  amazon_items     order_id, line, asin, title, quantity, unit_price, seller,
                   cost (its price plus its share of shipping, discounts
                   and tax, so an order's items add up to it exactly; for
                   Whole Foods orders, its share of fees and the tip too)
  amazon_matches   each payment's match: exact, ambiguous, unmatched, or
                   no_bank_charge (gift cards), with the transaction_id

Amazon's items, with their categories, are also in retailer_items (see fin
help sql), where retailer = 'amazon' and product is the ASIN.

The sign-in is kept encrypted in fin's data directory, with its key in the
Keychain. Your Chrome stays signed in; fin never changes it.`,
		examples: []string{
			"fin epoch 2025-05-01 && fin amazon login home",
			"fin amazon categorize --set 111-1234567-1234567#2 HOME_IMPROVEMENT --product",
			"fin sql \"select date, title, cost, category from retailer_items where retailer = 'amazon' order by date desc\"",
		},
		run: func(a *App) command { return a.cmdAmazon },
	},
	{
		name: "costco", usage: "fin costco [list|login|sync|categorize|profiles|logout]", group: groupMore,
		summary: "Itemize Costco receipts and costco.com orders (experimental)",
		detail: `Experimental. Reads your US Costco warehouse, gas station and car wash
receipts and your costco.com orders, with their items, using the sign-in
your Chrome profile holds. This uses Costco's undocumented website
endpoints, may be against its terms, and can break or be blocked at any
time. It is off until you connect an account. It sees only the signed-in
membership: what family buys with a Costco Shop Card you gave them is on
their receipts, not yours (buying the card is an order of yours).

  fin costco                     accounts, receipts, orders, items, matches
  fin costco login <name>         read the sign-in from Chrome, verify it,
                                 then sync; --profile P picks a Chrome
                                 profile; --no-sync connects only
  fin costco sync [name]          read receipts and orders; fin sync does too
  fin costco categorize          items without a category; --all lists all
                                 --set reads a JSON list on stdin, or takes
                                 <item> <category> [--detailed C] [--product]
  fin costco profiles            Chrome profiles and which are signed in
  fin costco logout <name>        forget the session and account's stored rows

Reads back to a week before fin epoch, or the oldest bank transaction, else
two years, in 90-day windows saved newest first; an interrupted initial
sync resumes at the next window. Later syncs read new days and reread the
last 60 days for returns, including any gap since the last successful sync.
Requests are one at a time, a few seconds apart; each order's details are
one request. COSTCO_RATE_LIMITED includes retry_at; do not retry before it.
COSTCO_SIGNIN_EXPIRED needs a fresh login.

Every money value is kept to the cent, and an order's or receipt's items
add up to its total. On a receipt, each item's cost is its amount plus its
share of the tax Costco charged: taxed lines (tax_flag Y) and their
discounts share it by amount; untaxed lines cost what they say. A discount
("/ 1234567") stays its own negative line; discount_for is the line it
takes money off. On an online order, Costco does not say which item a
coupon, fee or the tax belongs to, so each item's cost is its amount plus
its share of all of them, by amount. A receipt or order fin cannot read is
kept with its raw JSON and error, without items, and read again when fin's
parser changes; it never stops a sync. fin stores what Costco shows; it
guesses nothing.

Tables (fin sql):
  costco_receipts  account, barcode, date, warehouse_number, warehouse_name,
                   transaction_type, subtotal, tax, total, instant_savings,
                   error (why fin could not read it), raw (JSON)
  costco_items     account, barcode, line, item_number, title, quantity,
                   unit_price, amount, tax_flag, department, discount_for, cost
  costco_tenders   account, barcode, tender, type, description, card_last4,
                   amount, no_bank_charge: each payment on a receipt
  costco_orders    account, order_number, date, status, merchandise,
                   discount, shipping, fees, tax, total, error, raw (JSON)
  costco_order_items     account, order_number, line, item_number, title,
                         quantity, unit_price, amount, cost
  costco_order_payments  account, order_number, payment, type, amount,
                         no_bank_charge (coupons, shop cards)
  costco_matches   each payment's match and transaction_id: exact, ambiguous,
                   unmatched, no_bank_charge; source is warehouse or online,
                   order_id the barcode or order number. Same amount, a
                   Costco merchant/name, and the bank's authorized_date
                   (else date) within 3 days of a receipt or 10 of an order
                   (costco.com charges when it ships). card_last4 is the
                   card, not the bank account, so it is not used. A receipt
                   paid two ways matches each card payment on its own; a
                   receipt listing no payments is matched on its total
                   (payment 0). Several candidates on either side are
                   ambiguous, never guessed.

retailer_items includes Costco with retailer = 'costco', product = its item
number (a discount's is the item it discounts, so a product category covers
it), order_id = barcode or order number, line = the position, and
transaction_id = the first matched card payment. Item handles are
<account>/<barcode or order number>#<line>. Quantities can be fractional
(gallons, items sold by weight). Categories survive resyncs and reparsing.
fin sheet includes a Costco items tab. Avoid counting both items and their
matched bank charge as spending.`,
		examples: []string{
			"fin costco login home --profile Default",
			"fin costco categorize --set home/receipt-1#2 FOOD_AND_DRINK --product",
			"fin sql \"select date, title, cost, category from retailer_items where retailer = 'costco' order by date desc\"",
		},
		run: func(a *App) command { return a.cmdCostco },
	},
	{name: "sandbox-link", hidden: true, run: func(a *App) command { return a.cmdSandboxLink }},
	{name: "sandbox-reset-login", hidden: true, run: func(a *App) command { return a.cmdSandboxResetLogin }},
}

func findCommand(name string) (commandSpec, bool) {
	for _, c := range commands {
		if c.name == name {
			return c, true
		}
	}
	return commandSpec{}, false
}

const outputHelp = `  In a terminal, fin prints tables for people. When piped, or when an agent
  runs it, it prints JSON: one object per command with stable field names.
  --json      force JSON (for agents and scripts)
  --table     force the human-readable view
  --ui        open the same data as a page in your browser (fin help ui)
  Errors go to stderr ({"error": {"code", "message"}} in JSON) with exit code 1,
  or 2 for bad arguments. Exit 3 means some connections failed: stdout still
  has everything that worked, plus an "errors" array saying what to run.`

const envHelp = `  PLAID_ENV        sandbox or production; overrides fin env for one command
  FIN_CONFIG_DIR   state directory (default ~/.config/fin)
  FIN_DATA_DIR     local database directory (default $XDG_DATA_HOME/fin,
                   or ~/.local/share/fin)
  FIN_DEBUG        print what Plaid Link reports while waiting
  FIN_NO_UPDATE_CHECK  never ask GitHub whether a newer fin is out`

func (a *App) heading(s string) string {
	if a.human {
		return ui.Accent.Bold(true).Render(s)
	}
	return s
}

func (a *App) printUsage() {
	var b strings.Builder
	if a.human {
		b.WriteString(ui.Brand.Render("fin") + "  " + ui.Muted.Render("bank and brokerage data, on your machine") + "\n\n")
	}
	b.WriteString(wrapText(Tagline, 78) + "\n\n")
	if latest := a.availableUpdate(context.Background()); latest != "" {
		b.WriteString(updateNotice(latest) + "\n\n")
	}
	b.WriteString(a.heading("Usage:") + "  fin <command> [flags]\n")
	for _, group := range []string{groupStart, groupRead, groupLinks, groupMore} {
		b.WriteString("\n" + a.heading(group+":") + "\n")
		for _, c := range commands {
			if c.group == group && !c.hidden {
				fmt.Fprintf(&b, "  %-14s %s\n", c.name, c.summary)
			}
		}
	}
	b.WriteString("\n" + a.heading("Output:") + "\n" + outputHelp + "\n\n" + a.heading("Environment:") + "\n" + envHelp + "\n\n")
	b.WriteString("Run fin help <command> or fin <command> --help for flags and examples.\n")
	b.WriteString("New here? Start with fin init.\n")
	ui.Print(a.Stdout, b.String())
}

func (a *App) printCommandHelp(name string) int {
	c, ok := findCommand(name)
	if !ok || c.hidden {
		return a.fail(usageErr("unknown command %q; run fin help", name))
	}
	var b strings.Builder
	b.WriteString(a.heading("fin "+c.name) + " — " + c.summary + "\n\n")
	b.WriteString(a.heading("Usage:") + "\n  " + c.usage + "\n\n")
	b.WriteString(c.detail + "\n")
	if len(c.examples) > 0 {
		b.WriteString("\n" + a.heading("Examples:") + "\n")
		for _, e := range c.examples {
			b.WriteString("  " + e + "\n")
		}
	}
	b.WriteString("\nAdd --json for machine-readable output, --table for the human view.\n")
	ui.Print(a.Stdout, b.String())
	return exitOK
}
