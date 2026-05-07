package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/go-redis/redis/v8"
)

var ctx = context.Background()

// --- Data Structures ---

type Order struct {
	ID        string  `json:"id"`
	Side      string  `json:"side"` // "buy" or "sell"
	Price     float64 `json:"price"`
	Size      float64 `json:"size"`
	Timestamp float64 `json:"timestamp"`
}

type Trade struct {
	MakerOrderID string  `json:"maker_order_id"`
	TakerOrderID string  `json:"taker_order_id"`
	Price        float64 `json:"price"`
	Size         float64 `json:"size"`
	Timestamp    int64   `json:"timestamp"`
}

type OrderBook struct {
	Bids []Order // Sorted descending (highest bid first)
	Asks []Order // Sorted ascending (lowest ask first)
}

func NewOrderBook() *OrderBook {
	return &OrderBook{
		Bids: make([]Order, 0),
		Asks: make([]Order, 0),
	}
}

// --- Matching Logic ---

func (ob *OrderBook) ProcessOrder(taker Order, rdb *redis.Client) {
	if taker.Side == "buy" {
		ob.matchBuy(taker, rdb)
	} else {
		ob.matchSell(taker, rdb)
	}
}

func (ob *OrderBook) matchBuy(taker Order, rdb *redis.Client) {
	for len(ob.Asks) > 0 && taker.Size > 0 {
		bestAsk := &ob.Asks[0]
		if taker.Price < bestAsk.Price {
			break // No match possible
		}

		tradeSize := taker.Size
		if bestAsk.Size < tradeSize {
			tradeSize = bestAsk.Size
		}

		// Execute trade
		publishTrade(rdb, bestAsk.ID, taker.ID, bestAsk.Price, tradeSize)

		taker.Size -= tradeSize
		bestAsk.Size -= tradeSize

		if bestAsk.Size == 0 {
			ob.Asks = ob.Asks[1:] // Pop $O(1)$
		}
	}
	if taker.Size > 0 {
		ob.addBid(taker)
	}
}

func (ob *OrderBook) matchSell(taker Order, rdb *redis.Client) {
	for len(ob.Bids) > 0 && taker.Size > 0 {
		bestBid := &ob.Bids[0]
		if taker.Price > bestBid.Price {
			break // No match possible
		}

		tradeSize := taker.Size
		if bestBid.Size < tradeSize {
			tradeSize = bestBid.Size
		}

		// Execute trade
		publishTrade(rdb, bestBid.ID, taker.ID, bestBid.Price, tradeSize)

		taker.Size -= tradeSize
		bestBid.Size -= tradeSize

		if bestBid.Size == 0 {
			ob.Bids = ob.Bids[1:] // Pop $O(1)$
		}
	}
	if taker.Size > 0 {
		ob.addAsk(taker)
	}
}

func (ob *OrderBook) addBid(order Order) {
	// Binary search for insertion $O(\log n)$
	i := sort.Search(len(ob.Bids), func(i int) bool { return ob.Bids[i].Price < order.Price })
	ob.Bids = append(ob.Bids, Order{})
	copy(ob.Bids[i+1:], ob.Bids[i:])
	ob.Bids[i] = order
}

func (ob *OrderBook) addAsk(order Order) {
	// Binary search for insertion $O(\log n)$
	i := sort.Search(len(ob.Asks), func(i int) bool { return ob.Asks[i].Price > order.Price })
	ob.Asks = append(ob.Asks, Order{})
	copy(ob.Asks[i+1:], ob.Asks[i:])
	ob.Asks[i] = order
}

func publishTrade(rdb *redis.Client, makerID, takerID string, price, size float64) {
	trade := Trade{
		MakerOrderID: makerID,
		TakerOrderID: takerID,
		Price:        price,
		Size:         size,
		Timestamp:    time.Now().UnixNano(),
	}
	tradeJSON, _ := json.Marshal(trade)
	rdb.Publish(ctx, "engine:trades_out", tradeJSON)
}

// --- Main Loop ---

func main() {
	rdb := redis.NewClient(&redis.Options{Addr: "redis:6379"})
	ob := NewOrderBook()

	fmt.Println("⚡ Go Matching Engine Started. Listening for orders...")

	for {
		result, err := rdb.BLPop(ctx, 0, "engine:orders_in").Result()
		if err != nil {
			log.Println("Redis error:", err)
			continue
		}

		var order Order
		err = json.Unmarshal([]byte(result[1]), &order)
		if err != nil {
			log.Println("JSON parse error:", err)
			continue
		}

		ob.ProcessOrder(order, rdb)
	}
}