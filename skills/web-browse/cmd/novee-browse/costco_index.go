package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chinmay28/novee/skills/web-browse/page"
	"github.com/chinmay28/novee/skills/web-browse/session"
)

// Questions about what was bought at Costco ("when did I buy gift cards",
// "which receipts have a 24.99 item") need EVERY receipt read, not a few.
// A small model that opens receipts one by one reads a sample, answers as if
// it had read them all, and sends the owner a PDF per receipt on the way.
//
// So the tool keeps the text of every warehouse receipt and online order it
// has seen (a receipt never changes), brings that copy up to date, and
// answers the question itself from all of it: costco-gift-cards, costco-find.
// The first reading opens every receipt and takes minutes, so it is a
// background job that sends the owner the answer; after that only the last
// three months are looked at and the answer comes straight back.

// costcoEntry is one receipt or order of the kept copy.
type costcoEntry struct {
	Kind      string    `json:"kind"` // "warehouse" or "online"
	When      time.Time `json:"when"`
	Where     string    `json:"where"` // the warehouse
	Total     string    `json:"total"` // as the list shows it
	Return    bool      `json:"return,omitempty"`
	Cancelled bool      `json:"cancelled,omitempty"`
	Order     string    `json:"order,omitempty"` // an online order's number
	Read      time.Time `json:"read"`
	File      string    `json:"file"` // its text, next to the index
}

type costcoIndex struct {
	Synced  time.Time               `json:"synced"` // the last time the site was looked at
	Full    time.Time               `json:"full"`   // the last time every period was looked at
	Entries map[string]*costcoEntry `json:"entries"`
	// What the last full look and the last short look could not read; it goes
	// into every answer. Retry: some of it may work next time.
	FullNotes []string `json:"fullNotes,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Retry     bool     `json:"retry,omitempty"`
}

func (idx *costcoIndex) notes() []string {
	return append(append([]string{}, idx.FullNotes...), idx.Notes...)
}

func costcoDir() string { return filepath.Join(session.Dir(), "costco-receipts") }

func loadCostcoIndex() *costcoIndex {
	idx := &costcoIndex{Entries: map[string]*costcoEntry{}}
	if data, err := os.ReadFile(filepath.Join(costcoDir(), "index.json")); err == nil {
		_ = json.Unmarshal(data, idx)
	}
	if idx.Entries == nil {
		idx.Entries = map[string]*costcoEntry{}
	}
	return idx
}

func (idx *costcoIndex) save() error {
	if err := os.MkdirAll(costcoDir(), 0o700); err != nil {
		return err
	}
	data, _ := json.Marshal(idx)
	tmp := filepath.Join(costcoDir(), "index.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(costcoDir(), "index.json"))
}

func (idx *costcoIndex) keep(id string, e *costcoEntry, text string) error {
	if err := os.MkdirAll(costcoDir(), 0o700); err != nil {
		return err
	}
	e.File = unsafeName.ReplaceAllString(id, "-") + ".txt"
	e.Read = time.Now()
	if err := os.WriteFile(filepath.Join(costcoDir(), e.File), []byte(text), 0o600); err != nil {
		return err
	}
	idx.Entries[id] = e
	return nil
}

// costcoFresh is how long an answer may come from the kept copy without
// looking at the site again.
const costcoFresh = 30 * time.Minute

// needsFull says whether every period must be walked: the first time, and
// when the last look is so old that "Last 3 Months" no longer reaches it.
func (idx *costcoIndex) needsFull() bool {
	return idx.Full.IsZero() || idx.Retry || time.Since(idx.Synced) > 75*24*time.Hour
}

var (
	listCount  = regexp.MustCompile(`Showing \d+ - \d+ of (\d+)`)
	orderBlock = regexp.MustCompile(`(?i)\bcancel+ed\b`)
)

// costcoSync brings the kept copy up to date with the site: every period when
// full, otherwise the last three months. Receipts it already has are not
// opened again. The site must be open on the orders page, Warehouse tab.
func (a *app) costcoSync(ctx context.Context, idx *costcoIndex, full bool, progress func(string, int)) error {
	if progress == nil {
		progress = func(string, int) {}
	}
	var notes []string
	fetched, retry := 0, false
	_, err := a.withPage(func(p *page.Page) (int, error) {
		s, err := p.Snapshot(ctx)
		if err != nil {
			return exitError, err
		}
		sel, ok := named(s, "select", "Showing")
		if !ok {
			return exitError, errors.New("the Costco receipts page has no period drop-down; the site may have changed")
		}
		labels := sel.Options
		if !full {
			labels = nil
			for _, o := range sel.Options {
				if !periodYear.MatchString(o) { // "Last 3 Months"
					labels = append(labels, o)
				}
			}
			if len(labels) == 0 {
				labels = sel.Options
			}
		}

		// Warehouse receipts: the text of each pop-up.
		seen := map[string]bool{}
		for _, label := range labels {
			progress("warehouse receipts, "+label, fetched)
			count, want := 0, -1
			if err := eachPage(ctx, p, label, func(s page.Snapshot) (string, error) {
				if m := listCount.FindStringSubmatch(s.Text); m != nil && want < 0 {
					want, _ = strconv.Atoi(m[1])
				}
				top := ""
				occ := map[string]int{}
				for _, le := range listReceipts(s) {
					r := le.r
					key := r.String()
					if top == "" {
						top = key
					}
					n := occ[key]
					occ[key]++
					count++
					id := fmt.Sprintf("W %s %s %s#%d", r.When.Format("20060102-1504"), r.Total, map[bool]string{true: "return", false: "sale"}[r.Return], n)
					if seen[id] {
						continue
					}
					seen[id] = true
					if _, have := idx.Entries[id]; have {
						continue
					}
					s2, done, err := openReceipt(ctx, p, r, n)
					if err != nil {
						notes = append(notes, fmt.Sprintf("the warehouse receipt of %s could not be opened", key))
						retry = true
						continue
					}
					text := s2.Text
					done()
					if err := idx.keep(id, &costcoEntry{Kind: "warehouse", When: r.When, Where: r.Warehouse, Total: r.Total, Return: r.Return}, text); err != nil {
						return "", err
					}
					fetched++
					progress("warehouse receipts, "+label, fetched)
					session.Touch()
				}
				return top, nil
			}); err != nil {
				var slow *slowList
				if !errors.As(err, &slow) {
					return exitError, err
				}
				notes = append(notes, fmt.Sprintf("the warehouse receipts of %q did not load", label))
				retry = true
			}
			if want >= 0 && count != want {
				notes = append(notes, fmt.Sprintf("the site says %q has %d warehouse receipts, %d were listed", label, want, count))
			}
		}

		// Online orders: listed on the other tab, each with a page of its own.
		if s, err = p.Snapshot(ctx); err != nil {
			return exitError, err
		}
		tab, ok := named(s, "button", "Online")
		if !ok {
			notes = append(notes, "the orders page has no Online tab; online orders were not read")
			return exitOK, nil
		}
		if err := p.Click(ctx, tab.Ref); err != nil {
			return exitError, err
		}
		waitOnline(ctx, p)
		type order struct {
			id string
			e  *costcoEntry
		}
		var orders []order
		got := map[string]bool{}
		for _, label := range labels {
			progress("online orders, "+label, fetched)
			if err := eachPage(ctx, p, label, func(s page.Snapshot) (string, error) {
				top := ""
				for _, chunk := range strings.Split(strings.Join(strings.Fields(s.Text), " "), "Online Order Number ")[1:] {
					m := onlineEntry.FindStringSubmatch(chunk)
					if m == nil {
						continue
					}
					if top == "" {
						top = m[1]
					}
					when, err := time.Parse("01/02/2006", m[2])
					if err != nil || got[m[1]] {
						continue
					}
					got[m[1]] = true
					e := &costcoEntry{Kind: "online", When: when, Where: "online", Total: m[3], Order: m[1], Cancelled: orderBlock.MatchString(chunk)}
					id := "O " + m[1]
					// An order can still be cancelled or returned for a while: read a young one again.
					if old, have := idx.Entries[id]; have && time.Since(when) > 45*24*time.Hour && old.Total == e.Total && old.Cancelled == e.Cancelled {
						continue
					}
					orders = append(orders, order{id, e})
				}
				return top, nil
			}); err != nil {
				var slow *slowList
				if !errors.As(err, &slow) {
					return exitError, err
				}
				notes = append(notes, fmt.Sprintf("the online orders of %q did not load", label))
				retry = true
			}
		}
		for i, o := range orders {
			progress(fmt.Sprintf("online order %d of %d", i+1, len(orders)), fetched)
			s, err := openOrder(ctx, p, o.e.Order)
			if err != nil {
				if _, have := idx.Entries[o.id]; !have {
					notes = append(notes, fmt.Sprintf("the online order %s of %s could not be opened", o.e.Order, o.e.When.Format("01/02/2006")))
					retry = true
				}
				continue
			}
			text := s.Text
			if i := strings.Index(text, "Order Number "+o.e.Order); i > 0 { // leave out the site's menu
				text = text[i:]
			}
			if err := idx.keep(o.id, o.e, text); err != nil {
				return exitError, err
			}
			fetched++
			session.Touch()
		}
		return exitOK, nil
	})
	if err != nil {
		_ = idx.save() // what was read so far is not read again
		return err
	}
	idx.Synced = time.Now()
	if full {
		idx.Full, idx.FullNotes, idx.Notes, idx.Retry = idx.Synced, notes, nil, retry
	} else {
		idx.Notes = notes
	}
	return idx.save()
}

// costcoItem is one line of a receipt or order.
type costcoItem struct {
	Num      string
	Name     string
	Qty      int
	Unit     float64 // the price of one
	Amount   float64 // what the line comes to; negative for a discount or a return
	Food     bool    // warehouse: the line is marked E
	Tax      string  // warehouse: the letter after the amount
	Discount bool    // a coupon line: its name starts with "/"
}

// costcoDoc is a receipt or order with its lines read.
type costcoDoc struct {
	costcoEntry
	Items []costcoItem
}

var (
	whQty   = regexp.MustCompile(`^(\d+) @ (\d[\d,]*\.\d{2})$`)
	whItem  = regexp.MustCompile(`^(E )?(\d{1,8}) (.+?) (\d[\d,]*\.\d{2})(-)?(?: ([A-Z]))?$`)
	olItem  = regexp.MustCompile(`^Item (\d+)$`)
	olQty   = regexp.MustCompile(`^Quantity (\d+)$`)
	olMoney = regexp.MustCompile(`^\$[\d,]+\.\d{2}$`)
)

// warehouseItems reads the lines of a warehouse receipt. "2 @ 24.99" is the
// quantity and unit price of the item on the NEXT line.
func warehouseItems(text string) []costcoItem {
	var out []costcoItem
	qty, unit := 0, 0.0
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if strings.HasPrefix(line, "SUBTOTAL") {
			break
		}
		if m := whQty.FindStringSubmatch(line); m != nil {
			qty, _ = strconv.Atoi(m[1])
			unit = dollars(m[2])
			continue
		}
		m := whItem.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		it := costcoItem{Num: m[2], Name: m[3], Qty: 1, Amount: dollars(m[4]), Food: m[1] != "", Tax: m[6], Discount: strings.HasPrefix(m[3], "/")}
		it.Unit = it.Amount
		if qty > 1 && !it.Discount {
			it.Qty, it.Unit = qty, unit
		}
		if m[5] != "" {
			it.Amount, it.Unit = -it.Amount, -it.Unit
		}
		qty, unit = 0, 0
		out = append(out, it)
	}
	return out
}

// onlineItems reads the items of an order page: a name, "Item N", the price
// of one, "Quantity N", "Total" and what the line comes to.
func onlineItems(text string) []costcoItem {
	var out []costcoItem
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	for i := 1; i+4 < len(lines); i++ {
		m := olItem.FindStringSubmatch(lines[i])
		q := olQty.FindStringSubmatch(lines[i+2])
		if m == nil || q == nil || !olMoney.MatchString(lines[i+1]) || !olMoney.MatchString(lines[i+4]) {
			continue
		}
		qty, _ := strconv.Atoi(q[1])
		out = append(out, costcoItem{Num: m[1], Name: lines[i-1], Qty: qty, Unit: dollars(lines[i+1]), Amount: dollars(lines[i+4])})
	}
	return out
}

// docs reads every kept receipt and order, oldest first.
func (idx *costcoIndex) docs() []costcoDoc {
	var out []costcoDoc
	for _, e := range idx.Entries {
		data, err := os.ReadFile(filepath.Join(costcoDir(), e.File))
		if err != nil {
			continue
		}
		d := costcoDoc{costcoEntry: *e}
		if e.Kind == "online" {
			d.Items = onlineItems(string(data))
			if regexp.MustCompile(`(?m)^Cancelled$`).Match(data) {
				d.Cancelled = true
			}
		} else {
			d.Items = warehouseItems(string(data))
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].When.Equal(out[j].When) {
			return out[i].When.Before(out[j].When)
		}
		return out[i].File < out[j].File
	})
	return out
}

var (
	cardWords  = regexp.MustCompile(`(?i)\bGC\b|GIFT|E-?GIFT|SHOP ?CARD|\bCARDS?\b`)
	cardBrands = regexp.MustCompile(`(?i)DOORDASH|UBER|INSTACART|GRUBHUB|LYFT|SOUTHWEST|AIRBNB|ITUNES|GOOGLE ?PLAY|XBOX|PLAYSTATION|NINTENDO|NETFLIX|SPOTIFY|HULU|CINEMARK|FANDANGO`)
)

// giftCard says whether a line is a gift card, and whether that is certain.
// Online the name says so. A warehouse receipt abbreviates ("FOODCO GC",
// "RIDECO 24"): there a gift card is a line with a short item number that is
// neither food nor taxed, and it is certain when the name has a card word or
// a known brand in it.
func giftCard(kind string, it costcoItem) (is, sure bool) {
	if it.Discount {
		return false, false
	}
	if kind == "online" {
		is = regexp.MustCompile(`(?i)gift ?card|e-?gift|shop card`).MatchString(it.Name)
		return is, is
	}
	short := len(it.Num) <= 4 && !it.Food
	if cardWords.MatchString(it.Name) || (short && cardBrands.MatchString(it.Name)) {
		return true, true
	}
	if len(it.Num) <= 3 && !it.Food && it.Tax == "N" && (it.Unit >= 10 || it.Unit <= -10) {
		return true, false
	}
	return false, false
}

// packWords says what a pack of gift cards holds, from its name online:
// "DoorDash Two $50 eGift Cards" is "two $50 cards".
func packWords(name string) string {
	if m := cardPack.FindStringSubmatch(name); m != nil {
		return strings.ToLower(m[1]) + " $" + m[2] + " cards"
	}
	if m := oneCard.FindStringSubmatch(name); m != nil {
		return "a $" + m[1] + " card"
	}
	return name
}

// costcoQuery is what is asked of the kept receipts.
type costcoQuery struct {
	Cards   bool      `json:"cards,omitempty"` // every gift card
	Words   []string  `json:"words,omitempty"` // all of them in the item's name
	Amounts []float64 `json:"amounts,omitempty"`
	Year    int       `json:"year,omitempty"` // 0: every year
}

func (q costcoQuery) title() string {
	var what string
	switch {
	case q.Cards && len(q.Words) > 0:
		what = "Costco gift card purchases matching \"" + strings.Join(q.Words, " ") + "\""
	case q.Cards:
		what = "Costco gift card purchases"
	default:
		var parts []string
		if len(q.Words) > 0 {
			parts = append(parts, `"`+strings.Join(q.Words, " ")+`"`)
		}
		for _, a := range q.Amounts {
			parts = append(parts, usd(a))
		}
		what = "Costco purchases matching " + strings.Join(parts, " or ")
	}
	if q.Year > 0 {
		return fmt.Sprintf("%s in %d", what, q.Year)
	}
	return what + ", all years"
}

func sameMoney(a, b float64) bool { d := a - b; return d < 0.005 && d > -0.005 }

// parseCostcoQuery reads the words of costco-find: words of the item's name,
// amounts ("24.99", "$49.98") and at most one year.
func parseCostcoQuery(args []string) (costcoQuery, error) {
	var q costcoQuery
	amount := regexp.MustCompile(`^\$?(\d[\d,]*\.\d{2})$`)
	for _, a := range args {
		for _, f := range strings.Fields(a) {
			f = strings.Trim(f, `,;"'`)
			low := strings.ToLower(f)
			switch {
			case f == "" || low == "or" || low == "and" || low == "all" || low == "in":
			case amount.MatchString(f):
				q.Amounts = append(q.Amounts, dollars(amount.FindStringSubmatch(f)[1]))
			case regexp.MustCompile(`^\$\d+$`).MatchString(f):
				q.Amounts = append(q.Amounts, dollars(f[1:]+".00"))
			case regexp.MustCompile(`^(19|20)\d{2}$`).MatchString(f) && q.Year == 0:
				y, _ := strconv.Atoi(f)
				if y > time.Now().Year() {
					return q, fmt.Errorf("%d is in the future", y)
				}
				q.Year = y
			default:
				q.Words = append(q.Words, low)
			}
		}
	}
	return q, nil
}

type costcoHit struct {
	doc   costcoDoc
	text  string  // the line of the answer
	money float64 // what it adds to the total; 0 for a line that is not counted
	aside bool    // listed but not counted: cancelled, or the total of a receipt
}

// search answers a query from the kept receipts, oldest first.
func (idx *costcoIndex) search(q costcoQuery) []costcoHit {
	var hits []costcoHit
	// What a gift card bought online is worth says what the same card costs in the warehouse.
	type pack struct {
		name string
		unit float64
	}
	var packs []pack
	all := idx.docs()
	for _, d := range all {
		if d.Kind == "online" {
			for _, it := range d.Items {
				if is, _ := giftCard(d.Kind, it); is {
					packs = append(packs, pack{it.Name, it.Unit})
				}
			}
		}
	}
	for _, d := range all {
		if q.Year > 0 && d.When.Year() != q.Year {
			continue
		}
		where := d.Where
		if d.Kind == "online" {
			where = "online order"
		}
		head := d.When.Format("01/02/2006") + " " + where + ": "
		var shown []float64 // the amounts of the lines already listed for this receipt
		for _, it := range d.Items {
			note := ""
			if q.Cards {
				is, sure := giftCard(d.Kind, it)
				for _, w := range q.Words { // one brand: "doordash", "uber"
					is = is && strings.Contains(strings.ToLower(it.Name), w)
				}
				if !is {
					continue
				}
				if !sure {
					note = " (probably a gift card: the receipt only abbreviates the name)"
				} else if d.Kind == "warehouse" {
					for _, pk := range packs {
						if sameMoney(pk.unit, it.Unit) && strings.Contains(strings.ToLower(pk.name), strings.ToLower(strings.Fields(it.Name)[0])) {
							note = fmt.Sprintf(" (= %s)", packWords(pk.name))
							break
						}
					}
				}
			} else {
				ok := !it.Discount || len(q.Words) > 0
				low := strings.ToLower(it.Name + " " + it.Num)
				for _, w := range q.Words {
					ok = ok && strings.Contains(low, w)
				}
				if len(q.Amounts) > 0 {
					any := false
					for _, a := range q.Amounts {
						any = any || sameMoney(a, it.Amount) || sameMoney(a, it.Unit) || sameMoney(-a, it.Amount)
					}
					ok = ok && any
				}
				if !ok {
					continue
				}
			}
			line := head + it.Name
			if d.Kind == "warehouse" {
				line += " (item " + it.Num + ")"
			}
			if it.Qty > 1 {
				line += fmt.Sprintf(", %d x %s = %s", it.Qty, usd(it.Unit), usd(it.Amount))
			} else {
				line += ", " + usd(it.Amount)
			}
			shown = append(shown, it.Amount)
			line += note
			// What was paid for a single-item order can differ from the line: a discount on the order.
			if t := dollars(d.Total); d.Kind == "online" && len(d.Items) == 1 && !d.Cancelled && !sameMoney(t, it.Amount) {
				line += fmt.Sprintf(" (the order came to %s)", d.Total)
			}
			h := costcoHit{doc: d, text: line, money: it.Amount}
			switch {
			case d.Cancelled:
				h.text, h.money, h.aside = "Cancelled, not counted: "+line, 0, true
			case d.Return:
				h.text += " (on a return receipt)"
				if h.money > 0 {
					h.money = -h.money
				}
			}
			hits = append(hits, h)
		}
		// An amount can also be what a whole receipt came to.
		if !q.Cards && len(q.Words) == 0 {
			for _, a := range q.Amounts {
				t, dup := dollars(d.Total), false
				for _, v := range shown { // a receipt of one line: the line says it already
					dup = dup || sameMoney(v, t)
				}
				if !dup && (sameMoney(a, t) || sameMoney(-a, t)) {
					hits = append(hits, costcoHit{doc: d, text: head + "the whole receipt comes to " + d.Total, aside: true})
				}
			}
		}
	}
	return hits
}

// span words what the kept copy covers.
func (idx *costcoIndex) span(year int) string {
	var first, last time.Time
	nw, no := 0, 0
	for _, e := range idx.Entries {
		if year > 0 && e.When.Year() != year {
			continue
		}
		if e.Kind == "online" {
			no++
		} else {
			nw++
		}
		if first.IsZero() || e.When.Before(first) {
			first = e.When
		}
		if e.When.After(last) {
			last = e.When
		}
	}
	if nw+no == 0 {
		return "no receipts"
	}
	return fmt.Sprintf("%d warehouse receipts and %d online orders, %s to %s", nw, no, first.Format("01/02/2006"), last.Format("01/02/2006"))
}

// answer writes the reply to a query: a heading per year with a bullet per
// purchase, and the totals worked out here so that nobody adds up by hand.
// It also returns the one-line summary.
func (idx *costcoIndex) answer(q costcoQuery) (full, short string) {
	hits := idx.search(q)
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s\nFrom every receipt Costco lists: %s.\n", q.title(), idx.span(q.Year))
	counted, total := 0, 0.0
	for _, h := range hits {
		if !h.aside {
			counted++
			total += h.money
		}
	}
	if len(hits) == 0 {
		fmt.Fprint(b, "\nNothing found.\n")
		short = "nothing found in " + idx.span(q.Year)
	} else {
		const most = 70
		year, n, sum := 0, 0, 0.0
		closeYear := func() {
			if year != 0 && q.Year == 0 && n > 0 {
				fmt.Fprintf(b, "• %d total: %d, %s\n", year, n, usd(sum))
			}
		}
		for i, h := range hits {
			if i == most {
				fmt.Fprintf(b, "\n... and %d more lines; ask for one year or a narrower search to see them.\n", len(hits)-most)
				year = 0
				break
			}
			if y := h.doc.When.Year(); y != year {
				closeYear()
				year, n, sum = y, 0, 0
				fmt.Fprintf(b, "\n%d\n", y)
			}
			fmt.Fprintln(b, "• "+h.text)
			if !h.aside {
				n++
				sum += h.money
			}
		}
		closeYear()
		what := "purchases"
		if q.Cards {
			what = "gift card purchases"
		}
		if counted == 1 {
			what = strings.TrimSuffix(what, "s")
		}
		short = fmt.Sprintf("%d %s, %s together", counted, what, usd(total))
		fmt.Fprintf(b, "\nTotal: %s.\n", short)
		if aside := len(hits) - counted; aside > 0 {
			fmt.Fprintf(b, "Also listed but not counted: %d (a cancelled order, or the total of a whole receipt).\n", aside)
		}
	}
	for _, n := range idx.notes() {
		fmt.Fprintf(b, "⚠️ Check: %s.\n", n)
	}
	if n := len(idx.notes()); n > 0 {
		short += fmt.Sprintf("; %d things could not be read and are named at the end", n)
	}
	return strings.TrimSpace(b.String()), short
}

func (a *app) costcoGiftCardsCmd(ctx context.Context, args []string) (int, error) {
	return a.costcoAsk(ctx, "costco-gift-cards", args, true)
}

func (a *app) costcoFind(ctx context.Context, args []string) (int, error) {
	return a.costcoAsk(ctx, "costco-find", args, false)
}

// costcoAsk answers a question about what was bought, from every receipt.
func (a *app) costcoAsk(ctx context.Context, cmd string, args []string, cards bool) (int, error) {
	usage := "usage: costco-find WORDS or AMOUNTS [YEAR]. Examples: costco-find doordash, costco-find 24.99 49.98 2026, costco-find olive oil 2025"
	if cards {
		usage = "usage: costco-gift-cards [BRAND] [YEAR]. Examples: costco-gift-cards, costco-gift-cards 2026, costco-gift-cards doordash 2026"
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	noSend := fs.Bool("no-send", false, "")
	pos, err := parse(fs, args)
	if err != nil {
		return exitError, errors.New(usage)
	}
	if len(pos) > 0 && (pos[0] == "status" || pos[0] == "stop") {
		return a.yearPDF(ctx, "costco", pos[:1])
	}
	q, err := parseCostcoQuery(pos)
	if err != nil {
		return exitError, fmt.Errorf("%w. %s", err, usage)
	}
	q.Cards = cards
	if cards {
		// What is left of the words is a brand: "costco-gift-cards doordash 2026".
		var brand []string
		for _, w := range q.Words {
			switch strings.TrimSuffix(w, "s") {
			case "gift", "card", "giftcard", "egift", "costco", "bought", "purchase", "warehouse", "online", "the", "my", "every", "any":
			default:
				brand = append(brand, w)
			}
		}
		q.Words, q.Amounts = brand, nil
	} else if len(q.Words) == 0 && len(q.Amounts) == 0 {
		return exitError, errors.New(usage)
	}
	if job, running := currentJob(); running {
		fmt.Fprintf(a.out, "A background job is ALREADY RUNNING: %s. Only one runs at a time. Tell Chinmay it is still working and that the answer will arrive in the chat. Run nothing more.\n", job.describe())
		return exitOK, nil
	}
	idx := loadCostcoIndex()
	if time.Since(idx.Synced) < costcoFresh && !idx.Full.IsZero() {
		return a.costcoReply(idx, q, *noSend)
	}
	if ok, code, err := a.costcoWarehouse(ctx); !ok {
		if err == nil && !idx.Full.IsZero() {
			fmt.Fprintf(a.out, "\nMeanwhile, from the receipts read on %s (anything bought since is missing):\n", idx.Synced.Format("01/02/2006"))
			return a.costcoReply(idx, q, true)
		}
		return code, err
	}
	if idx.needsFull() {
		// Every receipt is opened: minutes. A job does it and sends the answer.
		data, _ := json.Marshal(q)
		logPath := filepath.Join(session.Dir(), "costco-job.log")
		_ = os.Remove(logPath)
		if err := session.Spawn("costco", append(append([]string{}, a.job...), "costco-search:"+string(data)), logPath); err != nil {
			return exitError, err
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			if _, ok := currentJob(); ok {
				fmt.Fprintf(a.out, "STARTED a background job. It reads EVERY Costco warehouse receipt and online order (all years the site lists) and sends Chinmay the complete answer itself: %s. The first time this takes about 15 minutes; after that such questions are answered at once.\nNow reply to Chinmay: \"I am reading every Costco receipt and online order. You will get the complete list here in about 15 minutes.\" Then stop. Do not open receipts yourself and do not run this again. If he asks how it is going: novee-browse %s status\n", q.title(), cmd)
				return exitOK, nil
			}
		}
		tail, _ := os.ReadFile(logPath)
		return exitError, fmt.Errorf("the job did not start: %s", strings.TrimSpace(string(tail)))
	}
	if err := a.costcoSync(ctx, idx, false, nil); err != nil {
		return exitError, err
	}
	return a.costcoReply(idx, q, *noSend)
}

// costcoReply prints the answer and, unless told not to, sends it to the
// owner as it is: a small model retyping forty lines drops and changes some.
func (a *app) costcoReply(idx *costcoIndex, q costcoQuery, noSend bool) (int, error) {
	full, short := idx.answer(q)
	fmt.Fprintln(a.out, "Verdict: "+short+".")
	fmt.Fprintln(a.out, "--- The complete answer, worked out by the tool from every receipt ---")
	fmt.Fprintln(a.out, full)
	fmt.Fprintln(a.out, "--- end of answer ---")
	if noSend || notifyLong(full) != nil {
		fmt.Fprintln(a.out, "This answer was NOT sent to Chinmay. Send him the text between the two marker lines exactly as it is, every line. Do not add up amounts yourself, do not leave lines out and do not open receipts. Run no more commands.")
		return exitOK, nil
	}
	fmt.Fprintf(a.out, "This complete answer was SENT to Chinmay in a separate message.\nNow reply to Chinmay: \"I checked every Costco receipt and online order (%s): %s. The full list with dates and prices is in the message above.\" Then stop. Do not repeat the list, do not add up amounts yourself and do not open receipts: every receipt was already read. Run no more commands. For another question about what was bought, run novee-browse costco-find or novee-browse costco-gift-cards again.\n", idx.span(q.Year), short)
	return exitOK, nil
}

// runCostcoSearch is the background job of costco-find and costco-gift-cards.
func (a *app) runCostcoSearch(ctx context.Context, job *yearJob, raw string) error {
	var q costcoQuery
	if err := json.Unmarshal([]byte(raw), &q); err != nil {
		return err
	}
	if ok, _, err := a.costcoWarehouse(ctx); err != nil {
		return err
	} else if !ok {
		return errors.New("Costco is not signed in. A sign-in link was sent; sign in and ask again")
	}
	idx := loadCostcoIndex()
	if err := a.costcoSync(ctx, idx, true, func(phase string, n int) {
		job.Phase, job.Fetched = phase, n
		job.save()
	}); err != nil {
		return err
	}
	full, _ := idx.answer(q)
	fmt.Fprintln(a.out, full)
	return notifyLong(full)
}

// notifyLong sends the owner a text of any length: a chat message holds
// about 4000 characters, so a long answer goes out in parts, cut between lines.
func notifyLong(text string) error {
	const most = 3500
	part := ""
	for _, line := range strings.Split(text, "\n") {
		if part != "" && len(part)+len(line) > most {
			if err := notifyOwner(strings.TrimRight(part, "\n")); err != nil {
				return err
			}
			part = ""
		}
		part += line + "\n"
	}
	if strings.TrimSpace(part) == "" {
		return nil
	}
	return notifyOwner(strings.TrimRight(part, "\n"))
}
