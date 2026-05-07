package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/btree"
)

var ctx = context.Background()

// --- Order & Node ---

type Order struct {
	ID        string  `json:"id"`
	Side      string  `json:"side"` // "buy" or "sell"
	Price     float64 `json:"price"`
	Size      float64 `json:"size"`
	Timestamp float64 `json:"timestamp"`
}

// OrderNode is one node in a per-price-level doubly linked list.
type OrderNode struct {
	Order
	prev *OrderNode
	next *OrderNode
}

// --- Price Level ---
//
// Each unique price point on one side of the book owns a PriceLevel.
// Orders within a level are kept in a FIFO doubly linked list so that
// time priority is preserved and head-dequeue is O(1).
//
// PriceLevel implements btree.Item so it can live directly inside the B-tree.

type PriceLevel struct {
	Price float64
	head  *OrderNode
	tail  *OrderNode
}

// Less satisfies btree.Item. Both bid and ask trees use natural ascending
// order; callers use Max() for best bid and Min() for best ask.
func (pl *PriceLevel) Less(than btree.Item) bool {
	return pl.Price < than.(*PriceLevel).Price
}

// Enqueue appends an order to the back of the FIFO queue. O(1).
func (pl *PriceLevel) Enqueue(o Order) *OrderNode {
	node := &OrderNode{Order: o}
	if pl.tail == nil {
		pl.head = node
		pl.tail = node
	} else {
		node.prev = pl.tail
		pl.tail.next = node
		pl.tail = node
	}
	return node
}

// Dequeue removes and returns the front (oldest) order. O(1).
func (pl *PriceLevel) Dequeue() *OrderNode {
	node := pl.head
	if node == nil {
		return nil
	}
	pl.head = node.next
	if pl.head != nil {
		pl.head.prev = nil
	} else {
		pl.tail = nil
	}
	node.next = nil
	node.prev = nil
	return node
}

// Remove splices an arbitrary node out of the list. O(1).
// Used for cancel-order support — the caller must already hold the node pointer
// (retrieved from OrderBook.orderMap).
func (pl *PriceLevel) Remove(node *OrderNode) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		pl.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		pl.tail = node.prev
	}
	node.prev = nil
	node.next = nil
}

func (pl *PriceLevel) IsEmpty() bool {
	return pl.head == nil
}

// --- Order Book ---

type OrderBook struct {
	Bids      *btree.BTree            // Max() == best bid (highest price)
	Asks      *btree.BTree            // Min() == best ask (lowest price)
	bidLevels map[float64]*PriceLevel // O(1) price → level on bid side
	askLevels map[float64]*PriceLevel // O(1) price → level on ask side
	orderMap  map[string]*OrderNode   // O(1) order-ID → node, required for cancel
}

func NewOrderBook() *OrderBook {
	return &OrderBook{
		Bids:      btree.New(32),
		Asks:      btree.New(32),
		bidLevels: make(map[float64]*PriceLevel),
		askLevels: make(map[float64]*PriceLevel),
		orderMap:  make(map[string]*OrderNode),
	}
}

// getOrCreateLevel returns the PriceLevel for price, inserting into the B-tree
// if this is a new price point. O(log n).
func (ob *OrderBook) getOrCreateLevel(price float64, tree *btree.BTree, levels map[float64]*PriceLevel) *PriceLevel {
	if pl, ok := levels[price]; ok {
		return pl
	}
	pl := &PriceLevel{Price: price}
	levels[price] = pl
	tree.ReplaceOrInsert(pl)
	return pl
}

// addRestingOrder places an unmatched order onto the correct side of the book.
// O(log n) to locate/create the price level, O(1) to enqueue.
func (ob *OrderBook) addRestingOrder(order Order, tree *btree.BTree, levels map[float64]*PriceLevel) {
	pl := ob.getOrCreateLevel(order.Price, tree, levels)
	node := pl.Enqueue(order)
	ob.orderMap[order.ID] = node
}

// removeLevel tears down a price level after its last order is consumed.
// O(log n) for the B-tree deletion.
func (ob *OrderBook) removeLevel(pl *PriceLevel, tree *btree.BTree, levels map[float64]*PriceLevel) {
	tree.Delete(pl)
	delete(levels, pl.Price)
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
	for taker.Size > 0 {
		item := ob.Asks.Min() // O(log n) — best ask
		if item == nil {
			break
		}
		bestAsk := item.(*PriceLevel)
		if taker.Price < bestAsk.Price {
			break
		}

		makerNode := bestAsk.head // O(1) — front of FIFO queue

		tradeSize := taker.Size
		if makerNode.Size < tradeSize {
			tradeSize = makerNode.Size
		}

		publishTrade(rdb, makerNode.ID, taker.ID, bestAsk.Price, tradeSize)

		taker.Size -= tradeSize
		makerNode.Size -= tradeSize

		if makerNode.Size == 0 {
			bestAsk.Dequeue() // O(1)
			delete(ob.orderMap, makerNode.ID)
			if bestAsk.IsEmpty() {
				ob.removeLevel(bestAsk, ob.Asks, ob.askLevels) // O(log n)
			}
		}
	}

	if taker.Size > 0 {
		ob.addRestingOrder(taker, ob.Bids, ob.bidLevels) // O(log n)
	}
}

func (ob *OrderBook) matchSell(taker Order, rdb *redis.Client) {
	for taker.Size > 0 {
		item := ob.Bids.Max() // O(log n) — best bid
		if item == nil {
			break
		}
		bestBid := item.(*PriceLevel)
		if taker.Price > bestBid.Price {
			break
		}

		makerNode := bestBid.head // O(1) — front of FIFO queue

		tradeSize := taker.Size
		if makerNode.Size < tradeSize {
			tradeSize = makerNode.Size
		}

		publishTrade(rdb, makerNode.ID, taker.ID, bestBid.Price, tradeSize)

		taker.Size -= tradeSize
		makerNode.Size -= tradeSize

		if makerNode.Size == 0 {
			bestBid.Dequeue() // O(1)
			delete(ob.orderMap, makerNode.ID)
			if bestBid.IsEmpty() {
				ob.removeLevel(bestBid, ob.Bids, ob.bidLevels) // O(log n)
			}
		}
	}

	if taker.Size > 0 {
		ob.addRestingOrder(taker, ob.Asks, ob.askLevels) // O(log n)
	}
}

// --- Trade Publication ---

type Trade struct {
	MakerOrderID string  `json:"maker_order_id"`
	TakerOrderID string  `json:"taker_order_id"`
	Price        float64 `json:"price"`
	Size         float64 `json:"size"`
	Timestamp    int64   `json:"timestamp"`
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
		if err = json.Unmarshal([]byte(result[1]), &order); err != nil {
			log.Println("JSON parse error:", err)
			continue
		}

		ob.ProcessOrder(order, rdb)
	}
}
