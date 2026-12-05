package fin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kilianc/fin/internal/amazon/amazontest"
	"github.com/kilianc/fin/internal/chrome"
	"github.com/kilianc/fin/internal/plaid"
)

const multiOrder = "111-0000001-0000001"

const paymentsAPI = "/payments-portal/data/iris/live/v1/data/manage/get-transactions"

// amazonApp is a test app with one bank Item holding an Amazon charge and a
// coffee, a Chrome profile signed in to a fake amazon.com, and that charge's
// order.
func amazonApp(t *testing.T) (*testApp, *amazontest.Server) {
	t.Helper()
	ta := newTestApp(t, chase)
	charge := tx("amz", "card", "2026-09-03", 51.99)
	charge.Name, charge.MerchantName = "AMAZON MARKETPLACE NAMZN.COM/BILL", ptr("Amazon")
	charge.PersonalFinanceCategory = &plaid.PersonalFinanceCategory{Primary: "GENERAL_MERCHANDISE", Detailed: "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES"}
	coffee := tx("coffee", "card", "2026-09-04", 4.25)
	coffee.PersonalFinanceCategory = &plaid.PersonalFinanceCategory{Primary: "FOOD_AND_DRINK", Detailed: "FOOD_AND_DRINK_COFFEE"}
	ta.fake.syncPages["tok-item-chase"] = func(string, int) (*plaid.TransactionsSyncResponse, error) {
		return &plaid.TransactionsSyncResponse{
			Added: []plaid.Transaction{charge, coffee}, NextCursor: "c1", TransactionsUpdateStatus: "HISTORICAL_UPDATE_COMPLETE",
			Accounts: []plaid.Account{{AccountID: "card", Name: "Platinum", Mask: ptr("1002"), Type: "credit"}},
		}, nil
	}

	srv := amazontest.New(t)
	page, err := os.ReadFile("../amazon/testdata/order-multi.html")
	if err != nil {
		t.Fatal(err)
	}
	srv.Orders[multiOrder] = page
	srv.Rows = append(srv.Rows,
		amazontest.Payment("-$51.99", "Sep 2, 2026", multiOrder, "Platinum Card®", "AMZN Mktp US", "Charged"),
		amazontest.Payment("-$10.00", "Sep 2, 2026", multiOrder, "Amazon Gift Card", "", "Charged"),
		amazontest.Payment("-$9.99", "Aug 2, 2026", "D01-0000003-0000003", "Visa", "Kindle", "Charged"),
	)
	ta.AmazonBase = srv.URL
	ta.Chrome = chrome.Chrome{
		Dir:         amazontest.ChromeDir(t, "peanuts", map[string]string{"Default": "Pat", "Profile 1": "Sam"}, map[string]string{"Default": "good"}),
		SafeStorage: func() (string, error) { return "peanuts", nil },
	}
	return ta, srv
}

func TestAmazonLoginSyncCategorizeAndSpending(t *testing.T) {
	ta, srv := amazonApp(t)

	code, body := ta.run(t, "amazon", "login", "pat", "--json")
	if code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	if sync := body["sync"].(map[string]any); sync["new_payments"] != 3.0 || sync["orders_read"] != 1.0 {
		t.Errorf("login sync = %v", sync)
	}
	if !strings.Contains(ta.stderr.String(), "Chrome Safe Storage") {
		t.Errorf("login did not warn about the Keychain prompt: %s", ta.stderr)
	}
	sealed, err := os.ReadFile(filepath.Join(ta.DataDir, "amazon", "sandbox-pat.session"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("good")) || bytes.Contains(sealed, []byte("session-token")) {
		t.Error("the session file holds the cookie in plain text")
	}
	if _, err := ta.secrets.Get("amazon.sandbox.pat.key"); err != nil {
		t.Errorf("session key not in the Keychain: %v", err)
	}

	// fin sync pulls the bank transactions and checks Amazon for new payments.
	code, body = ta.run(t, "sync", "--json")
	if code != exitOK {
		t.Fatalf("sync exit %d: %s", code, ta.stderr)
	}
	if views := body["amazon"].([]any); len(views) != 1 || views[0].(map[string]any)["new_payments"] != 0.0 {
		t.Errorf("sync amazon = %v", body["amazon"])
	}

	code, body = ta.run(t, "sql", "--json", "select match, count(*) as n from amazon_matches group by 1 order by 1")
	if code != exitOK {
		t.Fatalf("sql exit %d: %s", code, ta.stderr)
	}
	matches := map[string]float64{}
	for _, r := range body["rows"].([]any) {
		row := r.(map[string]any)
		matches[row["match"].(string)] = row["n"].(float64)
	}
	if matches["exact"] != 1 || matches["no_bank_charge"] != 1 || matches["unmatched"] != 1 {
		t.Errorf("matches = %v", matches)
	}

	code, body = ta.run(t, "amazon", "categorize", "--json")
	if items := body["items"].([]any); code != exitOK || len(items) != 3 {
		t.Fatalf("uncategorized = %v (exit %d)", body, code)
	}
	if code, _ := ta.run(t, "amazon", "categorize", "--set", multiOrder+"#1", "home_improvement", "--product", "--json"); code != exitOK {
		t.Fatalf("set exit %d: %s", code, ta.stderr)
	}
	ta.Stdin = strings.NewReader(`[{"item": "` + multiOrder + `#2", "category": "GENERAL_MERCHANDISE", "detailed": "GENERAL_MERCHANDISE_ELECTRONICS"}]`)
	if code, _ := ta.run(t, "amazon", "categorize", "--set", "--json"); code != exitOK {
		t.Fatalf("set from stdin exit %d: %s", code, ta.stderr)
	}
	if code, _ := ta.run(t, "amazon", "categorize", "--set", multiOrder+"#3", "SHOPPING", "--json"); code != exitUsage {
		t.Errorf("an unknown category was accepted (exit %d)", code)
	}

	_, body = ta.run(t, "sql", "--json", "select category from retailer_items where retailer = 'amazon' order by line")
	got := []any{}
	for _, r := range body["rows"].([]any) {
		got = append(got, r.(map[string]any)["category"])
	}
	if want := []any{"HOME_IMPROVEMENT", "GENERAL_MERCHANDISE", nil}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("item categories = %v, want %v", got, want)
	}

	code, body = ta.run(t, "amazon", "--json")
	acct := body["accounts"].([]any)[0].(map[string]any)
	if code != exitOK || acct["items"] != 3.0 || acct["uncategorized_items"] != 1.0 || acct["matched_payments"] != 1.0 || acct["profile"] != "Pat" {
		t.Errorf("amazon list = %v", acct)
	}

	// Amazon signs the session out: the bank still syncs, Amazon says what to run.
	srv.SignedIn = false
	code, body = ta.run(t, "sync", "--json")
	if code != exitPartial {
		t.Fatalf("sync after sign-out: exit %d, want %d", code, exitPartial)
	}
	errs := body["errors"].([]any)
	if len(errs) != 1 || errs[0].(map[string]any)["code"] != "AMAZON_SIGNIN_EXPIRED" || errs[0].(map[string]any)["action"] != "run fin amazon login pat" {
		t.Errorf("errors = %v", errs)
	}

	if code, _ := ta.run(t, "amazon", "logout", "pat", "--json"); code != exitOK {
		t.Fatalf("logout exit %d: %s", code, ta.stderr)
	}
	if _, err := os.Stat(filepath.Join(ta.DataDir, "amazon", "sandbox-pat.session")); !os.IsNotExist(err) {
		t.Error("session file left after logout")
	}
	if _, err := ta.secrets.Get("amazon.sandbox.pat.key"); err == nil {
		t.Error("session key left in the Keychain after logout")
	}
	_, body = ta.run(t, "sql", "--json", "select count(*) as n from amazon_items")
	if n := body["rows"].([]any)[0].(map[string]any)["n"]; n != 0.0 {
		t.Errorf("items left after logout = %v", n)
	}
}

func TestAmazonLoginNeedsAProfileSignedIn(t *testing.T) {
	ta, _ := amazonApp(t)
	ta.Chrome.Dir = amazontest.ChromeDir(t, "peanuts", map[string]string{"Default": "Pat", "Profile 1": "Sam"},
		map[string]string{"Default": "good", "Profile 1": "good"})
	code, _ := ta.run(t, "amazon", "login", "pat", "--json")
	if e := ta.stderrJSON(t); code != exitUsage || e["code"] != "PROFILE_REQUIRED" {
		t.Errorf("two signed-in profiles without --profile: exit %d, %v", code, e)
	}
	code, _ = ta.run(t, "amazon", "login", "pat", "--profile", "Sam", "--no-sync", "--json")
	if code != exitOK {
		t.Fatalf("--profile Sam: exit %d: %s", code, ta.stderr)
	}

	ta.Chrome.Dir = amazontest.ChromeDir(t, "peanuts", map[string]string{"Default": "Pat"}, nil)
	code, _ = ta.run(t, "amazon", "login", "home", "--json")
	if e := ta.stderrJSON(t); code != exitError || e["code"] != "AMAZON_NOT_SIGNED_IN" {
		t.Errorf("no profile signed in: exit %d, %v", code, e)
	}
	if code, _ := ta.run(t, "amazon", "login", "Not A Name", "--json"); code != exitUsage {
		t.Errorf("bad account name: exit %d", code)
	}
}

func TestAmazonRateLimitKeepsWhatWasRead(t *testing.T) {
	ta, srv := amazonApp(t)
	if code, _ := ta.run(t, "amazon", "login", "pat", "--no-sync", "--json"); code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	srv.PagesBeforeLimit = 1
	code, body := ta.run(t, "amazon", "sync", "--json")
	if code != exitPartial {
		t.Fatalf("exit %d, want %d: %s", code, exitPartial, ta.stderr)
	}
	if e := body["errors"].([]any)[0].(map[string]any); e["code"] != "AMAZON_RATE_LIMITED" {
		t.Errorf("error = %v", e)
	}
	if n := srv.Count(paymentsAPI); n != 2 {
		t.Errorf("payment pages asked for = %d, want 2: no retry after a 429", n)
	}
	_, body = ta.run(t, "sql", "--json", "select count(*) as n from amazon_payments")
	if n := body["rows"].([]any)[0].(map[string]any)["n"]; n != 2.0 {
		t.Errorf("payments kept from the first page = %v, want 2", n)
	}
	srv.PagesBeforeLimit = 0
	// Within the cooldown, fin doesn't ask Amazon at all.
	before := srv.Count(paymentsAPI)
	if code, body := ta.run(t, "amazon", "sync", "--json"); code != exitPartial || srv.Count(paymentsAPI) != before ||
		body["errors"].([]any)[0].(map[string]any)["code"] != "AMAZON_RATE_LIMITED" {
		t.Errorf("sync in the cooldown: exit %d, %d requests, %v", code, srv.Count(paymentsAPI)-before, body)
	}
	if lines, _ := os.ReadFile(filepath.Join(ta.DataDir, "amazon", "sandbox-pat.log")); !bytes.Contains(lines, []byte(" payments 429\n")) {
		t.Errorf("request log = %q", lines)
	}
	later := ta.Now().Add(retailerCooldown + time.Minute)
	ta.Now = func() time.Time { return later }
	if code, _ := ta.run(t, "amazon", "sync", "--json"); code != exitOK {
		t.Fatalf("second sync exit %d: %s", code, ta.stderr)
	}
	// The second sync goes on from the page Amazon refused, not from the top.
	if n := srv.Count(paymentsAPI) - before; n != 1 {
		t.Errorf("second sync read %d payment pages, want 1", n)
	}
	_, body = ta.run(t, "sql", "--json", "select count(*) as n from amazon_payments")
	if n := body["rows"].([]any)[0].(map[string]any)["n"]; n != 3.0 {
		t.Errorf("payments after finishing = %v, want 3", n)
	}
}

func TestAmazonReadsBackOnlyToTheEpoch(t *testing.T) {
	ta, srv := amazonApp(t)
	srv.Rows = append(srv.Rows, amazontest.Payment("-$5.00", "Jan 2, 2020", "114-0000005-0000005", "Visa", "AMZN Mktp US", "Charged"))
	if code, body := ta.run(t, "epoch", "2026-09-08", "--json"); code != exitOK || body["epoch"] != "2026-09-08" {
		t.Fatalf("fin epoch: exit %d, %v", code, body)
	}
	code, body := ta.run(t, "amazon", "login", "pat", "--json")
	if code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	// The epoch is in the database for queries, and Amazon is read from a week before it.
	_, q := ta.run(t, "sql", "--json", "select value from settings where key = 'epoch'")
	if v := q["rows"].([]any)[0].(map[string]any)["value"]; v != "2026-09-08" {
		t.Errorf("settings epoch = %v", v)
	}
	if sync := body["sync"].(map[string]any); sync["since"] != "2026-09-01" || sync["new_payments"] != 2.0 {
		t.Errorf("sync = %v; payments before the epoch were read", sync)
	}
	if n := srv.Count(paymentsAPI); n != 2 {
		t.Errorf("payments pages read = %d, want 2: it should stop at the first page past the epoch", n)
	}

	if code, body := ta.run(t, "epoch", "none", "--json"); code != exitOK || body["epoch"] != nil {
		t.Errorf("clearing the epoch: exit %d, %v", code, body)
	}

	// Without an epoch, Amazon is read back to a week before the bank history.
	ta2, _ := amazonApp(t)
	if code, _ := ta2.run(t, "sync", "--json"); code != exitOK {
		t.Fatalf("bank sync exit %d: %s", code, ta2.stderr)
	}
	_, body = ta2.run(t, "amazon", "login", "pat", "--json")
	if since := body["sync"].(map[string]any)["since"]; since != "2026-08-27" {
		t.Errorf("default epoch = %v, want a week before the oldest bank transaction (2026-09-03)", since)
	}
}

func TestAmazonSyncOrderReadsJustThatOrder(t *testing.T) {
	ta, srv := amazonApp(t)
	if code, _ := ta.run(t, "amazon", "login", "pat", "--json"); code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	payments, orders := srv.Count(paymentsAPI), srv.Count("/gp/css/summary/print.html")

	code, body := ta.run(t, "amazon", "sync", "--order", multiOrder, "--json")
	if code != exitOK {
		t.Fatalf("sync --order exit %d: %s", code, ta.stderr)
	}
	if v := body["amazon"].([]any)[0].(map[string]any); v["orders_read"] != 1.0 || v["new_payments"] != 0.0 {
		t.Errorf("sync --order = %v", v)
	}
	if srv.Count(paymentsAPI) != payments || srv.Count("/gp/css/summary/print.html") != orders+1 {
		t.Errorf("sync --order read payments %d→%d, orders %d→%d", payments, srv.Count(paymentsAPI), orders, srv.Count("/gp/css/summary/print.html"))
	}
	for _, id := range []string{"D01-0000003-0000003", "nope"} {
		if code, _ := ta.run(t, "amazon", "sync", "--order", id, "--json"); code != exitUsage {
			t.Errorf("--order %s exit %d, want usage", id, code)
		}
	}
	if code, _ := ta.run(t, "amazon", "sync", "--full", "--order", multiOrder, "--json"); code != exitUsage {
		t.Errorf("--full with --order exit %d, want usage", code)
	}
}

// A grocery order's page is elsewhere on the site. Being sent there must not
// stop the orders after it, or look like an expired sign-in.
func TestAmazonReadsGroceryOrders(t *testing.T) {
	ta, srv := amazonApp(t)
	const grocery = "114-0000009-0000009" // read before multiOrder: newest first
	page, err := os.ReadFile("../amazon/testdata/order-grocery.html")
	if err != nil {
		t.Fatal(err)
	}
	srv.Orders[grocery] = page
	srv.Moved = map[string]string{grocery: amazontest.GroceryPage + "?orderID=" + grocery}
	srv.Rows = append(srv.Rows,
		amazontest.Payment("-$7.00", "Nov 4, 2026", grocery, "Visa", "Amazon Tips", "Charged"),
		amazontest.Payment("-$19.00", "Nov 3, 2026", grocery, "Visa", "Amazon.com", "Charged"))

	code, body := ta.run(t, "amazon", "login", "pat", "--json")
	if code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	if sync := body["sync"].(map[string]any); sync["orders_read"] != 2.0 || sync["orders_unreadable"] != 0.0 || sync["orders_failed"] != 0.0 {
		t.Errorf("sync = %v", sync)
	}
	_, body = ta.run(t, "amazon", "--json")
	if acct := body["accounts"].([]any)[0].(map[string]any); acct["status"] != "ok" || acct["items"] != 6.0 {
		t.Errorf("account = %v", acct)
	}
	// The items add up to the order's payments, the tip included.
	_, body = ta.run(t, "sql", "--json", "select sum(cost) as cost from retailer_items where order_id = '"+grocery+"'")
	if row := body["rows"].([]any)[0].(map[string]any); row["cost"] != 26.0 {
		t.Errorf("grocery items = %v", row)
	}
}

func TestAmazonLoginRateLimitStartsTheCooldown(t *testing.T) {
	ta, srv := amazonApp(t)
	srv.Limited = 100
	code, _ := ta.run(t, "amazon", "login", "pat", "--profile", "Pat", "--no-sync", "--json")
	if e := ta.stderrJSON(t); code != exitError || e["code"] != "AMAZON_RATE_LIMITED" {
		t.Fatalf("exit=%d error=%v", code, e)
	}
	before := 0
	for _, n := range srv.Requests {
		before += n
	}
	code, _ = ta.run(t, "amazon", "login", "pat", "--profile", "Pat", "--no-sync", "--json")
	after := 0
	for _, n := range srv.Requests {
		after += n
	}
	if e := ta.stderrJSON(t); code != exitError || e["code"] != "AMAZON_RATE_LIMITED" || after != before {
		t.Errorf("login again skipped the cooldown: exit=%d error=%v requests %d→%d", code, e, before, after)
	}
}

func TestAmazonMovedToTheNewerPaymentsPage(t *testing.T) {
	ta, srv := amazonApp(t)
	newer := srv.Rows
	if code, _ := ta.run(t, "epoch", "2026-08-01", "--json"); code != exitOK {
		t.Fatalf("fin epoch: exit %d: %s", code, ta.stderr)
	}
	// The older page words the same payments its own way, and dates one a day earlier.
	srv.Classic = true
	srv.Rows = []json.RawMessage{
		amazontest.Payment("-$51.99", "Sep 1, 2026", multiOrder, "American Express ****0001", "AMZN Mktp US", "Charged"),
		amazontest.Payment("-$9.99", "Aug 2, 2026", "D01-0000003-0000003", "Visa ****0002", "Kindle", "Charged"),
	}
	if code, _ := ta.run(t, "amazon", "login", "pat", "--json"); code != exitOK {
		t.Fatalf("login exit %d: %s", code, ta.stderr)
	}
	srv.Classic, srv.Rows = false, newer
	check := func(when string, args ...string) {
		t.Helper()
		if code, _ := ta.run(t, args...); code != exitOK {
			t.Fatalf("%s: exit %d: %s", when, code, ta.stderr)
		}
		_, body := ta.run(t, "amazon", "--json")
		acct := body["accounts"].([]any)[0].(map[string]any)
		if acct["payments"] != 3.0 || acct["matched_payments"] != 1.0 || acct["ambiguous_payments"] != 0.0 {
			t.Errorf("%s: %v; want each payment once", when, acct)
		}
		_, body = ta.run(t, "sql", "--json", "select page, count(*) as n from amazon_payment_rows where removed_at is null group by 1 order by 1")
		if got, want := fmt.Sprint(body["rows"]), "[map[n:3 page:api] map[n:2 page:classic]]"; got != want {
			t.Errorf("%s: rows kept = %s, want %s", when, got, want)
		}
	}
	check("an ordinary sync", "sync", "--json")
	check("a full one", "amazon", "sync", "--full", "--json")
}
