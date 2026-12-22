package cache

import "testing"

func TestRedisClientDB(t *testing.T) {
	for value, want := range map[string]int{"": 0, "0": 0, "22": 22} {
		t.Setenv("REDIS_DB", value)
		client, err := NewRedisClient("localhost:6379")
		if err != nil {
			t.Fatal(err)
		}
		got := client.Options().DB
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("REDIS_DB=%q got %d, want %d", value, got, want)
		}
	}
}
