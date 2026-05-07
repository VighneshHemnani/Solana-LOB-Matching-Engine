import redis
import json
import random
import time
import threading
import sys

r = redis.Redis(host='redis', port=6379, decode_responses=True)

def generate_orders(num_orders, thread_id):
    pipeline = r.pipeline()
    
    for i in range(num_orders):
        order = {
            "id": f"ord_{thread_id}_{i}",
            "side": random.choice(["buy", "sell"]),
            "price": round(random.uniform(145.0, 155.0), 2), # Simulating SOL price
            "size": random.randint(1, 100),
            "timestamp": time.time()
        }
        pipeline.rpush("engine:orders_in", json.dumps(order))
        
        if i % 1000 == 0:
            pipeline.execute()
            
    pipeline.execute() 
    print(f"✅ Thread {thread_id} finished pushing {num_orders} orders.")

if __name__ == "__main__":
    total_orders = 100000
    threads_count = 10
    orders_per_thread = total_orders // threads_count

    print(f"🚀 Starting Stress Test: {total_orders} orders across {threads_count} threads...")
    start_time = time.time()

    threads = []
    for i in range(threads_count):
        t = threading.Thread(target=generate_orders, args=(orders_per_thread, i))
        threads.append(t)
        t.start()

    for t in threads:
        t.join()

    print(f"🏁 Finished pushing payload in {time.time() - start_time:.2f} seconds.")