package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/kilianc/fin/internal/amazon"
	"github.com/kilianc/fin/internal/money"
	"github.com/kilianc/fin/internal/plaid"
)

func amazonTx(id, date string, amount float64) plaid.Transaction {
	return plaid.Transaction{TransactionID: id, AccountID: "amex", Date: date, Amount: amount, Name: "AMAZON MARKETPLACE NAMZN.COM/BILL",
		MerchantName:            ptr("Amazon"),
		PersonalFinanceCategory: &plaid.PersonalFinanceCategory{Primary: "GENERAL_MERCHANDISE", Detailed: "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES"}}
}

func payment(key, date string, amount money.Cents, method string, orders ...string) amazon.Payment {
	return amazon.Payment{Key: key, Date: date, Amount: amount, Currency: "USD", Method: method, Descriptor: "AMZN Mktp US",
		Status: "Charged", OrderIDs: orders, Page: amazon.PageAPI, Raw: json.RawMessage(`{}`)}
}

func queryRows(t *testing.T, s *Store, q string) [][]any {
	t.Helper()
	res, err := s.Query(context.Background(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res.Rows
}

func TestAmazonMatchesAndCategories(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	d := ItemSync{ItemID: "item-amex", Item: "amex", Cursor: "c", SyncedAt: syncedAt,
		Accounts: []plaid.Account{{AccountID: "amex", Name: "Platinum", Mask: ptr("1002"), Type: "credit"}},
		Upserts: []plaid.Transaction{
			amazonTx("charge", "2026-09-03", 51.99),
			amazonTx("refund", "2026-09-10", -15.50),
			amazonTx("twin-1", "2026-08-01", 9.00),
			amazonTx("twin-2", "2026-08-02", 9.00),
			tx("coffee", "2026-09-05", 4.25),
		}}
	d.Upserts[4].AccountID = "amex"
	if err := s.Apply(ctx, d); err != nil {
		t.Fatal(err)
	}
	multi := "111-0000001-0000001"
	payments := []amazon.Payment{
		payment("p-charge", "2026-09-02", 5199, "Platinum Card®", multi),
		payment("p-refund", "2026-09-09", -1550, "Platinum Card®", multi),
		payment("p-gift", "2026-09-02", 1000, "Amazon Gift Card", multi),
		payment("p-twin", "2026-08-01", 900, "Visa", "112-0000009-0000009"),
		payment("p-lost", "2026-07-01", 3000, "Visa", "113-0000010-0000010"),
		payment("p-digital", "2026-07-01", 999, "Visa", "D01-0000011-0000011"),
	}
	if err := s.ApplyAmazonPayments(ctx, "pat", "Default", payments, syncedAt); err != nil {
		t.Fatal(err)
	}

	if err := s.PruneAmazonPayments(ctx, "pat", amazon.PageAPI, "2026-01-01", map[string]bool{"p-x": true}, syncedAt); err != nil {
		t.Fatal(err)
	}
	if rows := queryRows(t, s, `select count(*) from amazon_payments`); rows[0][0] != int64(0) {
		t.Fatalf("prune kept %v rows", rows[0][0])
	}
	if n := count(t, s, `select count(*) from amazon_payment_rows where removed_at is not null`); n != len(payments) {
		t.Fatalf("prune kept %d raw rows marked removed, want all %d", n, len(payments))
	}
	if err := s.ApplyAmazonPayments(ctx, "pat", "Default", payments, syncedAt); err != nil {
		t.Fatal(err)
	}
	keep := map[string]bool{}
	for _, p := range payments {
		keep[p.Key] = true
	}
	if err := s.PruneAmazonPayments(ctx, "pat", amazon.PageAPI, "2026-01-01", keep, syncedAt); err != nil {
		t.Fatal(err)
	}

	if got, _ := s.RetailerAccountState(ctx, "amazon", "pat"); got.CompleteSince != "2026-01-01" || got.Status != "ok" {
		t.Errorf("account state = %+v", got)
	}
	if got, _ := s.EarliestTransaction(ctx); got != "2026-08-01" {
		t.Errorf("earliest transaction = %q", got)
	}

	since := syncedAt.AddDate(0, 0, -60)
	fetch, err := s.AmazonOrdersToFetch(ctx, "pat", nil, since, syncedAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(fetch) != 3 || fetch[len(fetch)-1] != multi {
		t.Errorf("to fetch = %v, want the three physical orders", fetch)
	}

	page, err := os.ReadFile("../amazon/testdata/order-multi.html")
	if err != nil {
		t.Fatal(err)
	}
	o, err := amazon.ParseOrder(page)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyAmazonOrder(ctx, "pat", multi, page, o, nil, syncedAt); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyAmazonOrder(ctx, "pat", "112-0000009-0000009", []byte("<html>?</html>"), nil, amazon.ErrNotOrderPage, syncedAt); err != nil {
		t.Fatal(err)
	}
	fetch, _ = s.AmazonOrdersToFetch(ctx, "pat", nil, since, syncedAt)
	if len(fetch) != 1 || fetch[0] != "113-0000010-0000010" {
		t.Errorf("after reading two orders, to fetch = %v", fetch)
	}
	fetch, _ = s.AmazonOrdersToFetch(ctx, "pat", []string{multi}, since, syncedAt.Add(-time.Hour))
	if len(fetch) != 2 {
		t.Errorf("a new payment for an order should read it again: %v", fetch)
	}

	got := map[string][2]any{}
	for _, r := range queryRows(t, s, `select payment_key, match, transaction_id from amazon_matches`) {
		got[r[0].(string)] = [2]any{r[1], r[2]}
	}
	want := map[string][2]any{
		"p-charge":  {"exact", "charge"},
		"p-refund":  {"exact", "refund"},
		"p-gift":    {"no_bank_charge", nil},
		"p-twin":    {"ambiguous", nil},
		"p-lost":    {"unmatched", nil},
		"p-digital": {"unmatched", nil},
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: match = %v, want %v", k, got[k], w)
		}
	}

	uncategorized := ItemFilter{Uncategorized: true}
	items, err := s.RetailerItems(ctx, "amazon", uncategorized)
	if err != nil || len(items) != 3 || items[0].Item != multi+"#1" || items[0].Source != "none" ||
		items[0].Transaction == nil || *items[0].Transaction != "AMAZON MARKETPLACE NAMZN.COM/BILL · 2026-09-03" {
		t.Fatalf("uncategorized = %+v, %v", items, err)
	}
	err = s.SetCategories(ctx, "amazon", []CategoryChange{
		{Item: multi + "#1", Category: "HOME_IMPROVEMENT", CategoryDetailed: "HOME_IMPROVEMENT_HARDWARE", Product: true},
		{Item: multi + "#2", Category: "GENERAL_MERCHANDISE", CategoryDetailed: "GENERAL_MERCHANDISE_ELECTRONICS"},
	}, syncedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetCategories(ctx, "amazon", []CategoryChange{{Item: multi + "#9", Category: "X"}}, syncedAt); err == nil {
		t.Error("set a category on a missing item")
	}
	cats := map[string]any{}
	for _, r := range queryRows(t, s, `select item, category from retailer_items`) {
		cats[r[0].(string)] = r[1]
	}
	if cats[multi+"#1"] != "HOME_IMPROVEMENT" || cats[multi+"#2"] != "GENERAL_MERCHANDISE" || cats[multi+"#3"] != nil {
		t.Errorf("categories = %v", cats)
	}
	if left, _ := s.RetailerItems(ctx, "amazon", uncategorized); len(left) != 1 {
		t.Errorf("uncategorized after setting two = %d", len(left))
	}

	sums, err := s.AmazonSummaries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if a := sums["pat"]; a.Payments != 6 || a.Orders != 2 || a.Unreadable != 1 || a.Items != 3 || a.Uncategorized != 1 || a.Matched != 2 || a.Ambiguous != 1 {
		t.Errorf("summary = %+v", a)
	}

	// A newer parser reads kept pages again without asking Amazon.
	if _, err := s.db.ExecContext(ctx, `update amazon_orders set parser = 0`); err != nil {
		t.Fatal(err)
	}
	n, err := s.ReparseAmazonOrders(ctx, amazon.ParseOrder)
	if err != nil || n != 2 {
		t.Fatalf("reparsed %d, %v", n, err)
	}
	if rows := queryRows(t, s, `select count(*) from amazon_items`); rows[0][0] != int64(3) {
		t.Errorf("items after reparse = %v", rows[0][0])
	}

	if err := s.DeleteAmazonAccount(ctx, "pat"); err != nil {
		t.Fatal(err)
	}
	if rows := queryRows(t, s, `select (select count(*) from amazon_payment_rows) + (select count(*) from amazon_items) + (select count(*) from amazon_orders) +
		(select count(*) from item_categories) + (select count(*) from retailer_accounts)`); rows[0][0] != int64(0) {
		t.Errorf("rows left after delete = %v", rows[0][0])
	}
}

// classic is a payment as Amazon's older payments page words it.
func classic(key, date string, amount money.Cents, orders ...string) amazon.Payment {
	p := payment(key, date, amount, "American Express ****0001", orders...)
	p.Status, p.Page, p.Raw = "Completed", amazon.PageClassic, json.RawMessage(`{"page":"classic"}`)
	return p
}

// matchesByKey reads amazon_matches as payment_key -> "match transaction_id".
func matchesByKey(t *testing.T, s *Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range queryRows(t, s, `select payment_key, match || coalesce(' ' || transaction_id, '') from amazon_matches`) {
		out[r[0].(string)] = r[1].(string)
	}
	return out
}

func TestAmazonPaymentsFromBothPagesCountOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if err := s.Apply(ctx, ItemSync{ItemID: "item-amex", Item: "amex", Cursor: "c", SyncedAt: syncedAt,
		Accounts: []plaid.Account{{AccountID: "amex", Name: "Platinum", Type: "credit"}},
		Upserts: []plaid.Transaction{
			amazonTx("b-day", "2026-10-18", 21.50),
			amazonTx("b-ship-1", "2026-09-01", 30),
			amazonTx("b-ship-2", "2026-09-20", 30),
			amazonTx("b-refund", "2026-07-26", -16.40),
			amazonTx("b-new", "2026-11-02", 12),
		}}); err != nil {
		t.Fatal(err)
	}
	day, ships, close, thrice, refunded, late := "111-0000001-0000001", "111-0000002-0000002", "111-0000003-0000003",
		"111-0000004-0000004", "111-0000005-0000005", "111-0000006-0000006"
	api := []amazon.Payment{
		payment("a-day", "2026-10-18", 2150, "Platinum Card®", day),
		// Two real charges of one amount on one order, weeks apart.
		payment("a-ship-1", "2026-09-01", 3000, "Platinum Card®", ships),
		payment("a-ship-2", "2026-09-20", 3000, "Platinum Card®", ships),
		// Two more, on days that overlap once the pages date them differently.
		payment("a-close-1", "2026-06-02", 500, "Platinum Card®", close),
		payment("a-close-2", "2026-06-03", 500, "Platinum Card®", close),
		// Three on the same day.
		payment("a-thrice-1", "2026-03-08", -4400, "Platinum Card®", thrice),
		payment("a-thrice-2", "2026-03-08", -4400, "Platinum Card®", thrice),
		payment("a-thrice-3", "2026-03-08", -4400, "Platinum Card®", thrice),
		// A charge made after Amazon moved the account.
		payment("a-new", "2026-11-02", 1200, "Platinum Card®", late),
	}
	old := []amazon.Payment{
		classic("c-day", "2026-10-17", 2150, day),
		classic("c-ship-1", "2026-09-01", 3000, ships),
		classic("c-ship-2", "2026-09-19", 3000, ships),
		classic("c-close-1", "2026-06-01", 500, close),
		classic("c-close-2", "2026-06-02", 500, close),
		classic("c-thrice-1", "2026-03-07", -4400, thrice),
		classic("c-thrice-2", "2026-03-07", -4400, thrice),
		classic("c-thrice-3", "2026-03-07", -4400, thrice),
		// A refund only the classic page lists.
		classic("c-refund", "2026-07-26", -1640, refunded),
	}
	if err := s.ApplyAmazonPayments(ctx, "pen", "Default", old, syncedAt); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `select count(*) from amazon_payments`); n != len(old) {
		t.Errorf("payments from the classic page alone = %d, want %d", n, len(old))
	}
	// Another account's payment for the same order and amount is its own.
	if err := s.ApplyAmazonPayments(ctx, "pat", "Default", []amazon.Payment{classic("c-pat", "2026-10-17", 9900, day)}, syncedAt); err != nil {
		t.Fatal(err)
	}
	other := payment("a-day-99", "2026-10-18", 9900, "Visa", day)
	if err := s.ApplyAmazonPayments(ctx, "pen", "Default", append(api, other), syncedAt); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"a-day": "exact b-day", "a-ship-1": "exact b-ship-1", "a-ship-2": "exact b-ship-2",
		"a-close-1": "unmatched", "a-close-2": "unmatched",
		"a-thrice-1": "unmatched", "a-thrice-2": "unmatched", "a-thrice-3": "unmatched",
		"a-new": "exact b-new", "c-refund": "exact b-refund",
		"a-day-99": "unmatched", "c-pat": "unmatched",
	}
	same(t, "matches", matchesByKey(t, s), want)
	if n := count(t, s, `select count(*) from amazon_payment_rows`); n != len(old)+len(api)+2 {
		t.Errorf("raw rows = %d, want every one of %d", n, len(old)+len(api)+2)
	}
	if n := count(t, s, `select count(*) from amazon_payment_overlaps where classic_key = 'c-ship-2' and api_key = 'a-ship-2'
		or classic_key = 'c-close-2' and api_key = 'a-close-2'`); n != 2 {
		t.Errorf("same-amount charges not paired in date order")
	}
	if sums, err := s.AmazonSummaries(ctx); err != nil || sums["pen"].Payments != 11 || sums["pen"].Matched != 5 || sums["pen"].Ambiguous != 0 {
		t.Errorf("summary = %+v, %v", sums["pen"], err)
	}

	// A full read of the API removes only what the API stopped listing, and
	// keeps even that row.
	keep := map[string]bool{other.Key: true}
	for _, p := range api[:len(api)-1] {
		keep[p.Key] = true
	}
	if err := s.PruneAmazonPayments(ctx, "pen", amazon.PageAPI, "2026-01-01", keep, syncedAt); err != nil {
		t.Fatal(err)
	}
	delete(want, "a-new")
	same(t, "after a full read without a-new", matchesByKey(t, s), want)
	if n := count(t, s, `select count(*) from amazon_payment_rows`); n != len(old)+len(api)+2 {
		t.Errorf("raw rows after a full read = %d, want every one of %d", n, len(old)+len(api)+2)
	}
	if err := s.ApplyAmazonPayments(ctx, "pen", "Default", api, syncedAt); err != nil {
		t.Fatal(err)
	}
	want["a-new"] = "exact b-new"
	same(t, "after a-new came back", matchesByKey(t, s), want)
}

func TestAmazonPaymentsTableMovesToRawRows(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	// A store from before amazon_payments was a view.
	if _, err := s.db.ExecContext(ctx, `
		drop view amazon_payments;
		drop view amazon_payment_overlaps;
		drop table amazon_payment_rows;
		create table amazon_payments (
			payment_key varchar primary key, account varchar not null, date date not null, amount decimal(18, 4) not null,
			iso_currency_code varchar, payment_method varchar, descriptor varchar, status varchar, order_ids varchar[] not null, raw json);
		insert into amazon_payments values
			('c', 'pen', '2026-10-17', 21.50, 'USD', 'American Express ****0001', 'AMZN Mktp US', 'In Progress', ['114-1'], '{"page":"classic"}'),
			('a', 'pen', '2026-10-18', 21.50, 'USD', 'Platinum Card®', 'AMZN Mktp US', 'Charged', ['114-1'], '{"formattedDate":"Oct 18, 2026"}'),
			('null', 'pen', '2026-10-01', 1, 'USD', 'Visa', '', 'Charged', ['114-2'], null);`); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second open finds the view and has nothing to move
		s.Close()
		var err error
		if s, err = Open(ctx, path); err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		got := map[string]string{}
		for _, r := range queryRows(t, s, `select payment_key, page from amazon_payment_rows`) {
			got[r[0].(string)] = r[1].(string)
		}
		same(t, "raw rows", got, map[string]string{"c": "classic", "a": "api", "null": "api"})
		same(t, "payments", matchesByKey(t, s), map[string]string{"a": "unmatched", "null": "unmatched"})
	}
}
