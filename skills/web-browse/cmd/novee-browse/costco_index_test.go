package main

import (
	"reflect"
	"testing"
	"time"
)

// A receipt as the pop-up prints it; every name, number and price is made up.
const fakeReceipt = `In-Warehouse Receipt
NORTHTOWN #999
100 EXAMPLE RD
Member 000000000000
E 4011 APPLES 5.00 N
2 @ 30.00
555 FOODCO GC 60.00 N
123456 ***TOWELS*** 20.00 Y
654321 /TOWELS 4.00-
777 MOVIEHOUSE 45.00 N
SUBTOTAL 126.00
TAX 1.50
**** TOTAL 127.50
01/02/202612:004701234
TOTAL NUMBER OF ITEMS SOLD = 5`

func TestWarehouseItems(t *testing.T) {
	items := warehouseItems(fakeReceipt)
	if len(items) != 5 {
		t.Fatalf("want 5 lines, got %d: %+v", len(items), items)
	}
	// "2 @ 30.00" is the quantity of the gift card, not an item of its own.
	if gc := items[1]; gc.Name != "FOODCO GC" || gc.Qty != 2 || gc.Unit != 30 || gc.Amount != 60 {
		t.Errorf("the gift card line: %+v", gc)
	}
	if d := items[3]; !d.Discount || d.Amount != -4 {
		t.Errorf("the coupon line: %+v", d)
	}
	var cards, sure []string
	for _, it := range items {
		if is, s := giftCard("warehouse", it); is {
			cards = append(cards, it.Name)
			if s {
				sure = append(sure, it.Name)
			}
		}
	}
	if !reflect.DeepEqual(cards, []string{"FOODCO GC", "MOVIEHOUSE"}) || !reflect.DeepEqual(sure, []string{"FOODCO GC"}) {
		t.Errorf("gift cards %v, certain %v", cards, sure)
	}
}

func TestOnlineItems(t *testing.T) {
	items := onlineItems("Order Number 777003\nShipped\nDoorDash Two $50 eGift Cards\nItem 10003\n$40.00\nQuantity 2\nTotal\n$80.00\nDoorDash Two $50 eGift Cards\nBuy Again\nItem 10003\nWrite a Review")
	if len(items) != 1 || items[0].Qty != 2 || items[0].Unit != 40 || items[0].Amount != 80 || items[0].Name != "DoorDash Two $50 eGift Cards" {
		t.Fatalf("%+v", items)
	}
	// Cards bought online say what a pack is worth; the same price in the warehouse is the same pack.
	when := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	docs := []costcoDoc{
		{costcoEntry: costcoEntry{Kind: "online", When: when, Order: "777003"}, Items: items},
		{costcoEntry: costcoEntry{Kind: "online", When: when, Order: "777004", Cancelled: true}, Items: items},
		{costcoEntry: costcoEntry{Kind: "warehouse", When: when.AddDate(0, 1, 0)}, Items: []costcoItem{{Num: "555", Name: "DOORDASH GC", Qty: 1, Unit: 40, Amount: 40, Tax: "N"}}},
		{costcoEntry: costcoEntry{Kind: "warehouse", When: when.AddDate(0, 2, 0)}, Items: []costcoItem{{Num: "556", Name: "DOORDASH GC", Qty: 1, Unit: 99, Amount: 99, Tax: "N"}}},
	}
	cards, unknown := costcoCardsOf(docs, "doordash")
	if len(cards) != 2 || cards[0].Cards != 4 || cards[0].Face != 200 || cards[1].Where != "warehouse" || cards[1].Face != 100 || cards[1].Paid != 40 {
		t.Errorf("cards: %+v", cards)
	}
	if len(unknown) != 1 {
		t.Errorf("a warehouse card at a price no online pack has cannot be valued: %v", unknown)
	}
}

func TestCostcoQuery(t *testing.T) {
	q, err := parseCostcoQuery([]string{"olive oil", "24.99", "or", "$49.98", "2025"})
	if err != nil || !reflect.DeepEqual(q.Words, []string{"olive", "oil"}) || !reflect.DeepEqual(q.Amounts, []float64{24.99, 49.98}) || q.Year != 2025 {
		t.Errorf("%+v %v", q, err)
	}
	match := []listed{{r: costcoReceipt{When: time.Date(2026, 1, 2, 18, 30, 0, 0, time.UTC), Total: "$20.00"}},
		{r: costcoReceipt{When: time.Date(2026, 1, 2, 16, 5, 0, 0, time.UTC), Total: "$1,120.00"}}}
	for pick, want := range map[string]int{"": 0, "#2": 1, "2": 1, "4:05pm": 1, "16:05": 1, "$1,120.00": 1, "20.00": 0, "#3": -1, "9:00am": -1} {
		if got := pickReceipt(match, pick); got != want {
			t.Errorf("pickReceipt(%q) = %d, want %d", pick, got, want)
		}
	}
}
