import redis
import sys

r = redis.Redis(host='redis', port=6379, decode_responses=True)
pubsub = r.pubsub()
pubsub.subscribe('engine:trades_out')

print("🎧 Listening for executed trades from the Go engine...")

trades_count = 0
for message in pubsub.listen():
    if message['type'] == 'message':
        trades_count += 1
        sys.stdout.write(f"\rExecuted Trades: {trades_count}")
        sys.stdout.flush()