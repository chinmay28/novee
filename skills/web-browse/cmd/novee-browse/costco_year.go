package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chinmay28/novee/skills/web-browse/page"
	"github.com/chinmay28/novee/skills/web-browse/session"
)

// One PDF per calendar year with every original Costco receipt in it:
// warehouse receipts and online orders, oldest first.
//
// A year is a few dozen receipts, each opened and printed on the live page,
// so this takes minutes. No command the agent runs may take that long, and a
// model left to fetch receipts one by one sends the owner each of them. So
// the work is a background job: the command starts it and returns, the job
// sends the owner the finished PDFs itself, and while it runs the other
// commands leave the browser alone.

type yearJob struct {
	Store   string    `json:"store"` // "costco" or "doordash"
	Pid     int       `json:"pid"`
	Started time.Time `json:"started"`
	Years   string    `json:"years"` // "all" or "2024,2025"
	Phase   string    `json:"phase"`
	Fetched int       `json:"fetched"`
}

func jobFile() string { return filepath.Join(session.Dir(), "costco-job.json") }

func currentJob() (*yearJob, bool) {
	data, err := os.ReadFile(jobFile())
	if err != nil {
		return nil, false
	}
	var j yearJob
	if json.Unmarshal(data, &j) != nil || j.Pid == 0 || syscall.Kill(j.Pid, 0) != nil {
		return nil, false
	}
	return &j, true
}

func (j *yearJob) save() {
	data, _ := json.Marshal(j)
	_ = os.WriteFile(jobFile(), data, 0o600)
}

func (j *yearJob) describe() string {
	return fmt.Sprintf("%s, started %d minutes ago for %s; now: %s; %d receipts read so far",
		storeName[j.Store], int(time.Since(j.Started).Minutes()), j.Years, j.Phase, j.Fetched)
}

// parseYears turns "all" or a list of years into a filter; nil means every year.
func parseYears(args []string) (map[int]bool, string, error) {
	if len(args) == 1 && strings.EqualFold(args[0], "all") {
		return nil, "all years", nil
	}
	want := map[int]bool{}
	var names []string
	for _, a := range args {
		for _, f := range strings.FieldsFunc(a, func(r rune) bool { return r == ',' || r == ' ' }) {
			y, err := strconv.Atoi(f)
			if err != nil || y < 2000 || y > time.Now().Year() {
				return nil, "", fmt.Errorf("%q is not a year", f)
			}
			if !want[y] {
				want[y] = true
				names = append(names, f)
			}
		}
	}
	if len(want) == 0 {
		return nil, "", errors.New("no year given")
	}
	return want, strings.Join(names, ","), nil
}

var storeName = map[string]string{"costco": "Costco", "doordash": "DoorDash", "ubereats": "Uber Eats", "pge": "PG&E"}

func (a *app) costcoYearPDF(ctx context.Context, args []string) (int, error) {
	return a.yearPDF(ctx, "costco", args)
}

func (a *app) doordashYearPDF(ctx context.Context, args []string) (int, error) {
	return a.yearPDF(ctx, "doordash", args)
}

// yearPDF starts, shows or stops the job of a store.
func (a *app) yearPDF(ctx context.Context, store string, args []string) (int, error) {
	name, cmd := storeName[store], store+"-year-pdf"
	usage := fmt.Sprintf("usage: %s all | YEAR [YEAR ...] | status | stop. Examples: %s all, %s 2025", cmd, cmd, cmd)
	if len(args) == 0 {
		return exitError, errors.New(usage)
	}
	job, running := currentJob()
	switch args[0] {
	case "status":
		if !running {
			fmt.Fprintln(a.out, "No background job is running. The last one has finished and sent Chinmay its result.")
			return exitOK, nil
		}
		fmt.Fprintf(a.out, "A background job is RUNNING: %s. Chinmay gets the result in the chat when it is done. Run nothing more.\n", job.describe())
		return exitOK, nil
	case "stop":
		if !running {
			fmt.Fprintln(a.out, "No background job was running.")
			return exitOK, nil
		}
		_ = syscall.Kill(job.Pid, syscall.SIGTERM)
		_ = os.Remove(jobFile())
		fmt.Fprintln(a.out, "The background job was stopped. Nothing was sent.")
		return exitOK, nil
	}
	_, names, err := parseYears(args)
	if err != nil {
		return exitError, fmt.Errorf("%w. %s", err, usage)
	}
	if running {
		fmt.Fprintf(a.out, "A background job is ALREADY RUNNING: %s. Only one runs at a time; do not start another. Tell Chinmay it is still working and that the PDFs will arrive in the chat.\n", job.describe())
		return exitOK, nil
	}
	if _, err := exec.LookPath("gs"); err != nil {
		return exitError, errors.New("Ghostscript is needed to join PDFs and is not installed (sudo apt install ghostscript)")
	}
	// Find out now whether the site is signed in, so that the model can say so.
	if store == "costco" {
		if ok, code, err := a.costcoWarehouse(ctx); !ok {
			return code, err
		}
	} else if ok, code, err := a.signedIn(ctx, shops[store].url(), name); !ok {
		return code, err
	}
	logPath := filepath.Join(session.Dir(), "costco-job.log")
	_ = os.Remove(logPath)
	if err := session.Spawn("costco", append(append([]string{}, a.job...), store+":"+strings.Join(args, ",")), logPath); err != nil {
		return exitError, err
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if _, ok := currentJob(); ok {
			fmt.Fprintf(a.out, "STARTED a background job for %s, %s. It opens every receipt, joins them into ONE PDF per calendar year and sends those PDFs to Chinmay itself. It takes about 5 minutes per year.\nNow reply to Chinmay: \"I am collecting your %s receipts for %s. You will get one PDF per year here in a few minutes.\" Then stop. Do not fetch receipts yourself and do not run this again. If he asks how it is going: novee-browse %s status\n", name, names, name, names, cmd)
			return exitOK, nil
		}
	}
	tail, _ := os.ReadFile(logPath)
	return exitError, fmt.Errorf("the job did not start: %s", strings.TrimSpace(string(tail)))
}

// costcoJobMain is the detached process that does the work.
func costcoJobMain(arg string) int {
	a := &app{out: os.Stdout}
	exe, _ := os.Executable()
	a.keeper, a.viewer, a.job = []string{exe, "_keeper"}, []string{exe, "_viewer"}, []string{exe, "_costcojob"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	store, years, _ := strings.Cut(arg, ":")
	job := &yearJob{Store: strings.TrimSuffix(store, "-spending"), Pid: os.Getpid(), Started: time.Now(), Years: years, Phase: "opening the site"}
	job.save()
	defer os.Remove(jobFile())
	if store == "costco-search" {
		job.Store, job.Years = "costco", "every receipt"
		job.save()
		if err := a.runCostcoSearch(ctx, job, years); err != nil {
			fmt.Fprintln(a.out, "ERROR:", err)
			_ = notifyOwner("Costco: reading the receipts stopped before it was done. " + err.Error() + " Ask again to continue; what was read is kept.")
			return exitError
		}
		return exitOK
	}
	want, names, err := parseYears(strings.Split(years, ","))
	if err == nil {
		job.Years = names
		if store == "pge-report" {
			job.Store = "pge"
			job.save()
			for y := range want {
				err = a.runPGEReport(ctx, job, y)
			}
		} else if sh, spending := shops[strings.TrimSuffix(store, "-spending")], strings.HasSuffix(store, "-spending"); sh != nil && spending {
			err = a.runShopSpending(ctx, sh, job, want)
		} else if sh != nil {
			err = a.runShopJob(ctx, sh, job, want)
		} else {
			err = a.runYearJob(ctx, job, want)
		}
	}
	if err != nil {
		fmt.Fprintln(a.out, "ERROR:", err)
		_ = notifyOwner(storeName[job.Store] + ": the job stopped before it was done. " + err.Error())
		return exitError
	}
	return exitOK
}

// doc is one fetched receipt or order.
type doc struct {
	When time.Time
	Path string
	Kind string // "warehouse" or "online"
}

var onlineEntry = regexp.MustCompile(`Order Number\s+(\d+)\s+(\d{2}/\d{2}/\d{4})\s+Total\s+(-?\$[\d,]+\.\d{2})`)

func (a *app) runYearJob(ctx context.Context, job *yearJob, want map[int]bool) error {
	if ok, _, err := a.costcoWarehouse(ctx); err != nil {
		return err
	} else if !ok {
		return errors.New("Costco is not signed in. A sign-in link was sent; sign in and ask again")
	}
	work := filepath.Join(session.Dir(), "costco-job")
	_ = os.RemoveAll(work)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	wanted := func(t time.Time) bool { return want == nil || want[t.Year()] }
	var docs []doc
	failed := 0
	keep := func(kind, name string, when time.Time, data []byte) error {
		path := filepath.Join(work, name+".pdf")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		docs = append(docs, doc{When: when, Path: path, Kind: kind})
		job.Fetched = len(docs)
		job.save()
		session.Touch()
		return nil
	}

	_, err := a.withPage(func(p *page.Page) (int, error) {
		s, err := p.Snapshot(ctx)
		if err != nil {
			return exitError, err
		}
		sel, ok := named(s, "select", "Showing")
		if !ok {
			return exitError, errors.New("the Costco receipts page has no period drop-down; the site may have changed")
		}
		// The periods that can hold a wanted year, newest first.
		var labels []string
		for _, o := range sel.Options {
			m := periodYear.FindStringSubmatch(o)
			if m == nil || want == nil {
				labels = append(labels, o) // "Last 3 Months", or every period
				continue
			}
			y, _ := strconv.Atoi(m[1])
			if want[y] || (want[y-1] && strings.Contains(o, "December")) {
				labels = append(labels, o)
			}
		}

		// Warehouse receipts: each opens in a pop-up on the list page.
		seen := map[string]bool{}
		for _, label := range labels {
			job.Phase = "warehouse receipts, " + label
			job.save()
			if err := eachPage(ctx, p, label, func(s page.Snapshot) (string, error) {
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
					id := fmt.Sprintf("%s#%d", key, n)
					if !wanted(r.When) || seen[id] {
						continue
					}
					seen[id] = true
					data, err := fetchReceipt(ctx, p, r, n)
					if err != nil {
						fmt.Fprintf(a.out, "could not fetch %s: %v\n", key, err)
						failed++
						continue
					}
					if err := keep("warehouse", fmt.Sprintf("W-%s-%d", r.When.Format("20060102-1504"), len(docs)), r.When, data); err != nil {
						return "", err
					}
				}
				return top, nil
			}); err != nil {
				var slow *slowList
				if !errors.As(err, &slow) {
					return exitError, err
				}
				fmt.Fprintln(a.out, err)
				failed++
			}
		}

		// Online orders: listed on the other tab, each with a details page of its own.
		s, err = p.Snapshot(ctx)
		if err != nil {
			return exitError, err
		}
		type order struct {
			Num  string
			When time.Time
		}
		var orders []order
		if tab, ok := named(s, "button", "Online"); ok {
			if err := p.Click(ctx, tab.Ref); err != nil {
				return exitError, err
			}
			waitOnline(ctx, p)
			got := map[string]bool{}
			for _, label := range labels {
				job.Phase = "online orders, " + label
				job.save()
				if err := eachPage(ctx, p, label, func(s page.Snapshot) (string, error) {
					top := ""
					for _, m := range onlineEntry.FindAllStringSubmatch(strings.Join(strings.Fields(s.Text), " "), -1) {
						when, err := time.Parse("01/02/2006", m[2])
						if err != nil {
							continue
						}
						if top == "" {
							top = m[1]
						}
						if wanted(when) && !got[m[1]] {
							got[m[1]] = true
							orders = append(orders, order{m[1], when})
						}
					}
					return top, nil
				}); err != nil {
					var slow *slowList
					if !errors.As(err, &slow) {
						return exitError, err
					}
					fmt.Fprintln(a.out, err)
					failed++
				}
			}
		}
		for i, o := range orders {
			job.Phase = fmt.Sprintf("online order %d of %d", i+1, len(orders))
			job.save()
			data, err := fetchOrder(ctx, p, o.Num)
			if err != nil {
				fmt.Fprintf(a.out, "could not fetch online order %s: %v\n", o.Num, err)
				failed++
				continue
			}
			if err := keep("online", "O-"+o.When.Format("20060102")+"-"+o.Num, o.When, data); err != nil {
				return exitError, err
			}
		}
		return exitOK, nil
	})
	if err != nil {
		return err
	}

	return a.sendYearPDFs(ctx, job, docs, failed, func(ds []doc) string {
		on := 0
		for _, d := range ds {
			if d.Kind == "online" {
				on++
			}
		}
		return fmt.Sprintf("%d warehouse receipts and %d online orders", len(ds)-on, on)
	})
}

// sendYearPDFs joins the fetched receipts into one PDF per calendar year,
// oldest first, and sends each to the owner. count words the receipts of a year.
func (a *app) sendYearPDFs(ctx context.Context, job *yearJob, docs []doc, failed int, count func([]doc) string) error {
	name := storeName[job.Store]
	// One PDF per calendar year, oldest receipt first.
	job.Phase = "joining the PDFs"
	job.save()
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].When.Before(docs[j].When) })
	byYear := map[int][]doc{}
	var years []int
	for _, d := range docs {
		if _, ok := byYear[d.When.Year()]; !ok {
			years = append(years, d.When.Year())
		}
		byYear[d.When.Year()] = append(byYear[d.When.Year()], d)
	}
	if len(years) == 0 {
		return notifyOwner(fmt.Sprintf("%s receipts: the site lists no receipts or orders for %s.", name, job.Years))
	}
	outDir := filepath.Join(outDir(), job.Store)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return err
	}
	for _, y := range years {
		ds := byYear[y]
		var in []string
		for _, d := range ds {
			in = append(in, d.Path)
		}
		out := filepath.Join(outDir, fmt.Sprintf("%s-receipts-%d.pdf", strings.ReplaceAll(name, " ", ""), y))
		if err := mergePDFs(ctx, out, in); err != nil {
			return err
		}
		caption := fmt.Sprintf("%s %d: %s, %s to %s, oldest first.", name, y, count(ds),
			ds[0].When.Format("01/02/2006"), ds[len(ds)-1].When.Format("01/02/2006"))
		fmt.Fprintln(a.out, caption, out)
		if err := notifyOwnerFile(caption, out); err != nil {
			return fmt.Errorf("the PDF for %d is saved as %s but could not be sent: %w", y, out, err)
		}
	}
	if failed > 0 {
		return notifyOwner(fmt.Sprintf("%s receipts: done, but %d receipts could not be opened and are missing from the PDFs. Ask again to retry.", name, failed))
	}
	if len(years) > 1 {
		return notifyOwner(fmt.Sprintf("%s receipts: done. One PDF each for %s.", name, strings.Trim(strings.Join(strings.Fields(fmt.Sprint(years)), ", "), "[]")))
	}
	return nil
}

// slowList is the error of a period whose list never appeared.
type slowList struct{ label string }

func (e *slowList) Error() string {
	return fmt.Sprintf("Costco's list for %q did not load; run the command again", e.label)
}

var emptyList = regexp.MustCompile(`(?i)\bno (orders|receipts|purchases|transactions|results|records)\b|\bno\b[^.\n]{0,40}\b(available|found)\b`)

// listTop is what identifies the list on the page: its first receipt or order.
func listTop(s page.Snapshot) string {
	if ls := listReceipts(s); len(ls) > 0 {
		return ls[0].r.String()
	}
	if m := onlineEntry.FindStringSubmatch(strings.Join(strings.Fields(s.Text), " ")); m != nil {
		return m[1]
	}
	return ""
}

// waitList waits for the list to be there after a period was chosen or a page
// turned. The site empties the list and fetches the new one, which takes from
// one to several seconds; read too early the page shows nothing, and a period
// full of orders looked like an empty one. The list is there when it shows
// entries other than prev, or says in words that it has none.
func waitList(ctx context.Context, p *page.Page, prev string, limit time.Duration) (page.Snapshot, bool) {
	var s page.Snapshot
	for deadline := time.Now().Add(limit); ; time.Sleep(300 * time.Millisecond) {
		var err error
		if s, err = p.Snapshot(ctx); err == nil && !s.Dialog {
			if top := listTop(s); top != "" && top != prev {
				return s, true
			} else if top == "" && prev == "" && emptyList.MatchString(s.Text) {
				return s, true
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return s, false
		}
	}
}

// waitOnline waits, after the Online tab was pressed, for the warehouse
// receipts to be gone from the page and the orders (or the word that there
// are none) to be there. Read too early the page still shows the receipts.
func waitOnline(ctx context.Context, p *page.Page) {
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && ctx.Err() == nil; time.Sleep(300 * time.Millisecond) {
		if s, err := p.Snapshot(ctx); err == nil && len(listReceipts(s)) == 0 &&
			(onlineEntry.MatchString(strings.Join(strings.Fields(s.Text), " ")) || emptyList.MatchString(s.Text)) {
			return
		}
	}
}

// wholeList scrolls the list to its end and returns the page as it is then.
// The orders list draws two entries and adds the rest only as the page is
// scrolled down: read unscrolled, a period showed its two newest orders and
// the others were never seen.
func wholeList(ctx context.Context, p *page.Page, s page.Snapshot) page.Snapshot {
	count := func(s page.Snapshot) int {
		return len(listReceipts(s)) + len(onlineEntry.FindAllString(strings.Join(strings.Fields(s.Text), " "), -1))
	}
	n, same := count(s), 0
	// The warehouse list is not built that way: it has pages, and says how many receipts there are.
	if n == 0 || len(listReceipts(s)) > 0 {
		return s
	}
	// The next entries can take seconds to arrive: the list is whole when five
	// seconds of scrolling have added nothing.
	for round := 0; round < 80 && same < 4 && ctx.Err() == nil; round++ {
		if same > 0 { // lists that load on scrolling want to see the page move
			_ = p.ScrollBy(ctx, -1)
		}
		if err := p.Scroll(ctx, "bottom"); err != nil {
			break
		}
		next, err := p.Snapshot(ctx)
		if err != nil {
			break
		}
		if m := count(next); m > n {
			n, same = m, 0
		} else {
			same++
		}
		s = next
	}
	return s
}

// eachPage shows a period and calls visit for every page of its list. visit
// returns what identifies the page (its first entry); "" ends the walk.
// visit may open and close pop-ups.
func eachPage(ctx context.Context, p *page.Page, label string, visit func(page.Snapshot) (string, error)) error {
	s, err := p.Snapshot(ctx)
	if err != nil {
		return err
	}
	sel, ok := named(s, "select", "Showing")
	if !ok {
		return errors.New("the period drop-down is gone; the site may have changed")
	}
	if err := p.Select(ctx, sel.Ref, label); err != nil {
		return err
	}
	if s, ok = waitList(ctx, p, "", 20*time.Second); !ok {
		return &slowList{label}
	}
	for n := 0; n < 40 && ctx.Err() == nil; n++ {
		s = wholeList(ctx, p, s)
		top, err := visit(s)
		if err != nil || top == "" {
			return err
		}
		if s, err = p.Snapshot(ctx); err != nil { // visit may have renumbered the page
			return err
		}
		next, ok := named(s, "button", "Go to next page")
		if !ok {
			return nil
		}
		if err := p.Click(ctx, next.Ref); err != nil {
			return err
		}
		if s, ok = waitList(ctx, p, top, 10*time.Second); !ok { // the button led nowhere: that was the last page
			return nil
		}
	}
	return ctx.Err()
}

// openReceipt opens the pop-up of the occ-th list entry that reads like r and
// returns what it shows, and a function that closes it again.
func openReceipt(ctx context.Context, p *page.Page, r costcoReceipt, occ int) (page.Snapshot, func(), error) {
	s, err := p.Snapshot(ctx)
	if err != nil {
		return s, nil, err
	}
	var target *page.Element
	n := 0
	for _, le := range listReceipts(s) {
		if le.r.String() == r.String() {
			if n == occ {
				target = &le.e
				break
			}
			n++
		}
	}
	if target == nil {
		return s, nil, errors.New("its button is not on the page any more")
	}
	if err := p.Click(ctx, target.Ref); err != nil {
		return s, nil, err
	}
	closePopup := func() {
		for i := 0; i < 8; i++ {
			s, err := p.Snapshot(ctx)
			if err != nil || !s.Dialog {
				return
			}
			if c, ok := named(s, "button", "Close"); ok {
				_ = p.Click(ctx, c.Ref)
			} else {
				time.Sleep(500 * time.Millisecond)
			}
		}
	}
	date := r.When.Format("01/02/2006")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		if s, err = p.Snapshot(ctx); err != nil {
			closePopup()
			return s, nil, err
		}
		// A return is listed under the date of the purchase but carries the date of the return.
		if s.Dialog && (strings.Contains(s.Text, date) || (r.Return && strings.Contains(s.Text, "TOTAL"))) {
			return s, closePopup, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			closePopup()
			return s, nil, errors.New("the receipt did not open")
		}
	}
}

// fetchReceipt opens the pop-up of a list entry, prints it and closes it again.
func fetchReceipt(ctx context.Context, p *page.Page, r costcoReceipt, occ int) ([]byte, error) {
	_, done, err := openReceipt(ctx, p, r, occ)
	if err != nil {
		return nil, err
	}
	defer done()
	return p.ContentPDF(ctx)
}

// openOrder shows the details page of an online order, once its items are on it.
func openOrder(ctx context.Context, p *page.Page, num string) (page.Snapshot, error) {
	var s page.Snapshot
	ok, err := p.Hash(ctx, `(ordersandpurchases|orderdetails).*$`, "orderdetails/"+num)
	if err != nil {
		return s, err
	}
	if !ok {
		return s, errors.New("the address of the orders page has changed")
	}
	start, last := time.Now(), ""
	for deadline := start.Add(30 * time.Second); ; time.Sleep(700 * time.Millisecond) {
		if s, err = p.Snapshot(ctx); err != nil {
			return s, err
		}
		// The page draws its heading first and the items after: wait for the items, and for the text to stand still.
		if strings.Contains(s.Text, num) && strings.Contains(s.Text, "Order Details") && strings.Contains(s.Text, "Total") {
			if (len(onlineItems(s.Text)) > 0 || time.Since(start) > 12*time.Second) && s.Text == last {
				return s, nil
			}
			last = s.Text
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return s, errors.New("the order page did not load")
		}
	}
}

// fetchOrder shows the details page of an online order and prints its content.
func fetchOrder(ctx context.Context, p *page.Page, num string) ([]byte, error) {
	s, err := openOrder(ctx, p, num)
	if err != nil {
		return nil, err
	}
	for _, e := range s.Elements { // the price breakdown is folded away
		if e.Name == "Show Details" && (e.Kind == "button" || e.Kind == "link") {
			_ = p.Click(ctx, e.Ref)
			break
		}
	}
	return p.ContentPDF(ctx)
}

// mergePDFs joins PDFs in order with Ghostscript. Pictures in them (store
// logos, drop-off photos) are reduced to screen quality; text stays text.
func mergePDFs(ctx context.Context, out string, in []string) error {
	gs, err := exec.LookPath("gs")
	if err != nil {
		return errors.New("Ghostscript is needed to join PDFs and is not installed (sudo apt install ghostscript)")
	}
	for _, quality := range []string{"/ebook", "/screen"} {
		args := append([]string{"-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=pdfwrite", "-dPDFSETTINGS=" + quality,
			"-dAutoRotatePages=/None", "-sOutputFile=" + out}, in...)
		if msg, err := exec.CommandContext(ctx, gs, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("joining the PDFs failed: %v: %s", err, strings.TrimSpace(string(msg)))
		}
		if st, err := os.Stat(out); err == nil && st.Size() < 45<<20 { // a chat takes files up to about 50 MB
			break
		}
	}
	return nil
}
