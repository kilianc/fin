package amazon

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kilianc/fin/internal/money"
	"golang.org/x/net/html"
)

// groceryItems is the element that lists the items of a grocery order, such
// as Whole Foods. Amazon sends those orders' printable page elsewhere, where
// it has its own layout: named by element ID, with no data-component.
const groceryItems = "ufpo-od-item-list-section"

var (
	groceryDate   = regexp.MustCompile(`Ordered ([A-Z][a-z]+ [0-9]{1,2}, [0-9]{4})`)
	groceryCard   = regexp.MustCompile(`ending in ([0-9]{4})`)
	groceryRow    = regexp.MustCompile(`^([A-Z0-9]{10})-item-grid-row$`)
	amountPattern = regexp.MustCompile(`[+-]?\s*\$[0-9][0-9,]*(?:\.[0-9]{1,2})?`)
)

// parseGrocery reads a grocery order's page. Items show what each line came
// to, not a unit price; Grand Total includes the fees and the tip, so the
// items' costs do too.
func parseGrocery(doc *html.Node) (*Order, error) {
	summary := findFirst(doc, func(n *html.Node) bool { return attr(n, "id") == "order-summary" })
	if summary == nil {
		return nil, ErrNotOrderPage
	}
	about := text(summary)
	o := &Order{ID: orderIDPattern.FindString(about), Summary: map[string]money.Cents{}, Items: []Item{}}
	if !ValidOrderID(o.ID) {
		return nil, ErrNotOrderPage
	}
	m := groceryDate.FindStringSubmatch(about)
	if m == nil {
		return nil, fmt.Errorf("amazon: order %s has no date: %w", o.ID, ErrNotOrderPage)
	}
	day, err := time.Parse("January 2, 2006", m[1])
	if err != nil {
		return nil, fmt.Errorf("amazon: order %s date %q: %w", o.ID, m[1], err)
	}
	o.Date = day.Format("2006-01-02")
	if m := groceryCard.FindStringSubmatch(about); m != nil {
		o.CardLast4 = m[1]
	}

	// Each charge is a label in a dt and its amount in the dd after it.
	label, total := "", false
	for _, n := range findAll(summary, "dt", "dd") {
		if n.Data == "dt" {
			label = strings.TrimSuffix(text(n), ":")
			continue
		}
		if v, ok := lastAmount(n); ok && label != "" {
			o.Summary[label] = v
			total = total || strings.EqualFold(label, "Grand Total")
		}
		label = ""
	}
	if !total {
		return nil, fmt.Errorf("amazon: order %s has no grand total: %w", o.ID, ErrNotOrderPage)
	}
	o.readSummary()
	o.RefundTotal = refundTotal(doc)

	store := ""
	if logo := findFirst(doc, func(n *html.Node) bool { return hasClass(n, "ufpo-brand-logo") }); logo != nil {
		store = attr(logo, "alt")
	}
	var lines []money.Cents
	for _, row := range findAll(doc, "div") {
		m := groceryRow.FindStringSubmatch(attr(row, "id"))
		if m == nil {
			continue
		}
		it := Item{Line: len(o.Items) + 1, ASIN: m[1], Quantity: 1, Seller: store}
		if a := findFirst(row, func(n *html.Node) bool { return n.Data == "a" && strings.Contains(attr(n, "href"), it.ASIN) }); a != nil {
			it.Title = text(a)
		}
		price := findFirst(row, func(n *html.Node) bool { return attr(n, "id") == it.ASIN+"-item-total-price" })
		if it.Title == "" || price == nil {
			return nil, fmt.Errorf("amazon: order %s item %d has no title or price: %w", o.ID, it.Line, ErrNotOrderPage)
		}
		line, ok := lastAmount(price)
		if !ok {
			return nil, fmt.Errorf("amazon: order %s item %d has no price: %w", o.ID, it.Line, ErrNotOrderPage)
		}
		// The quantity is a count, or a weight ("0.98 lb"), which is one item.
		if q := findFirst(row, func(n *html.Node) bool { return hasClass(n, "a-span1") && hasClass(n, "a-text-center") }); q != nil {
			if c, err := strconv.Atoi(text(q)); err == nil && c > 0 {
				it.Quantity = c
			}
		}
		n := money.Cents(it.Quantity)
		it.UnitPrice = (line + n/2) / n
		lines = append(lines, line)
		o.Items = append(o.Items, it)
	}
	if len(o.Items) == 0 {
		return nil, fmt.Errorf("amazon: order %s has no items: %w", o.ID, ErrNotOrderPage)
	}
	cost(o, lines)
	return o, nil
}

// lastAmount is the last dollar amount in n's text: a reduced fee shows the
// old amount, struck out, before the one charged.
func lastAmount(n *html.Node) (money.Cents, bool) {
	all := amountPattern.FindAllString(text(n), -1)
	if len(all) == 0 {
		return 0, false
	}
	v, err := money.Parse(all[len(all)-1])
	return v, err == nil
}

// findFirst is the first element under n, n included, that match accepts.
func findFirst(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findFirst(c, match); f != nil {
			return f
		}
	}
	return nil
}
