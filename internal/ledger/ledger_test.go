package ledger

import (
	"context"
	"testing"

	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

// fakeSettler records calls instead of touching a database.
type fakeSettler struct {
	fills   []store.Fill
	cancels []int64 // order IDs
}

func (f *fakeSettler) SettleTrade(_ context.Context, fill store.Fill) (bool, error) {
	f.fills = append(f.fills, fill)
	return true, nil
}

func (f *fakeSettler) SettleCancel(_ context.Context, _ string, orderID, _ int64) (bool, error) {
	f.cancels = append(f.cancels, orderID)
	return true, nil
}

func TestApply(t *testing.T) {
	fake := &fakeSettler{}
	l := New(fake)
	ctx := context.Background()

	input := []events.Event{
		{EventID: "e1", Type: "TRADE", Symbol: "TCS", PricePaise: 100, Quantity: 2, BuyOrderID: 2, SellOrderID: 1, BuyerID: 20, SellerID: 10},
		{EventID: "e2", Type: "ORDER_CANCELLED", OrderID: 5, Reason: "USER"},            // API already did it
		{EventID: "e3", Type: "ORDER_CANCELLED", OrderID: 6, Reason: "MARKET_LEFTOVER"}, // ledger releases
		{EventID: "e4", Type: "ORDER_CANCELLED", OrderID: 7, Reason: "SELF_TRADE"},      // ledger releases
		{EventID: "e5", Type: "SOMETHING_NEW"},                                          // ignored
	}
	for _, ev := range input {
		if err := l.Apply(ctx, ev); err != nil {
			t.Fatalf("Apply(%s): %v", ev.EventID, err)
		}
	}

	if len(fake.fills) != 1 || fake.fills[0].EventID != "e1" || fake.fills[0].BuyerID != 20 || fake.fills[0].Quantity != 2 {
		t.Errorf("fills = %+v", fake.fills)
	}
	if len(fake.cancels) != 2 || fake.cancels[0] != 6 || fake.cancels[1] != 7 {
		t.Errorf("cancels = %v, want [6 7]", fake.cancels)
	}
}
