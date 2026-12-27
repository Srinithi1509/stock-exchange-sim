package events

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
)

func TestFromEngine(t *testing.T) {
	trade := FromEngine(engine.Event{
		Type: engine.EventTrade, Symbol: "TCS", Sequence: 7,
		Trade: &engine.Trade{PricePaise: 350000, Quantity: 10, BuyOrderID: 2, SellOrderID: 1, BuyerID: 20, SellerID: 10},
	})
	if trade.Type != "TRADE" || trade.Symbol != "TCS" || trade.Sequence != 7 ||
		trade.PricePaise != 350000 || trade.BuyOrderID != 2 || trade.SellerID != 10 {
		t.Errorf("trade = %+v", trade)
	}
	if len(trade.EventID) != 36 { // "evt_" + 32 hex chars
		t.Errorf("event id %q", trade.EventID)
	}

	cancel := FromEngine(engine.Event{
		Type: engine.EventOrderCancelled, Symbol: "INFY", Sequence: 8,
		Cancel: &engine.Cancel{OrderID: 5, UserID: 3, Side: engine.Buy, Remaining: 4, Reason: engine.ReasonMarketLeftover},
	})
	if cancel.Type != "ORDER_CANCELLED" || cancel.OrderID != 5 || cancel.Side != "BUY" ||
		cancel.Remaining != 4 || cancel.Reason != "MARKET_LEFTOVER" {
		t.Errorf("cancel = %+v", cancel)
	}
	if trade.EventID == cancel.EventID {
		t.Error("event IDs must be unique")
	}
}

// TestPublisherSendsToJetStream needs NATS running (docker compose up -d).
func TestPublisherSendsToJetStream(t *testing.T) {
	nc, err := nats.Connect(nats.DefaultURL, nats.Timeout(time.Second))
	if err != nil {
		t.Skipf("NATS not available (start it with: docker compose up -d): %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Unique names so this test never touches the real EXCHANGE stream.
	suffix := fmt.Sprint(time.Now().UnixNano())
	names := Names{Stream: "TEST_" + suffix, SubjectPrefix: "test" + suffix, Consumer: "c"}
	stream, err := SetupStream(ctx, js, names)
	if err != nil {
		t.Fatal(err)
	}
	defer js.DeleteStream(ctx, names.Stream)

	pub := NewPublisher(js, names, 10)
	go pub.Run(ctx)
	pub.Handle(engine.Event{Type: engine.EventTrade, Symbol: "TCS", Sequence: 1,
		Trade: &engine.Trade{PricePaise: 100, Quantity: 1, BuyOrderID: 2, SellOrderID: 1, BuyerID: 2, SellerID: 1}})
	pub.Close()
	<-pub.Done()

	cons, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{AckPolicy: jetstream.AckExplicitPolicy})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	for msg := range batch.Messages() {
		if want := names.SubjectPrefix + ".trades.TCS"; msg.Subject() != want {
			t.Errorf("subject = %q, want %q", msg.Subject(), want)
		}
		var ev Event
		if err := json.Unmarshal(msg.Data(), &ev); err != nil {
			t.Fatal(err)
		}
		got = append(got, ev)
		_ = msg.Ack()
	}
	if len(got) != 1 || got[0].Type != "TRADE" || got[0].PricePaise != 100 {
		t.Errorf("got %+v", got)
	}
}
