// Package cache 缓存封装：默认 Redis；当 Redis 不可用且允许降级时使用进程内存储。
//
// 统一 key 前缀、JSON 序列化、空值防穿透；内存实现用于单机开发/演示/测试，
// 多实例生产部署应使用 Redis（分布式锁、跨实例失效依赖 Redis）。
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache 带命名空间的缓存客户端封装。
type Cache struct {
	rdb    *redis.Client
	prefix string

	mu     sync.RWMutex
	mem    map[string]memEntry
	memSet map[string]map[string]time.Time // 集合：key -> member -> 过期时间
}

type memEntry struct {
	val      string
	expireAt time.Time // 零值表示永不过期
}

func (e memEntry) expired(now time.Time) bool {
	return !e.expireAt.IsZero() && now.After(e.expireAt)
}

// New 构造缓存。rdb 为 nil 时使用进程内存储（单机模式）。
func New(rdb *redis.Client, prefix string) *Cache {
	c := &Cache{rdb: rdb, prefix: prefix}
	if rdb == nil {
		c.mem = make(map[string]memEntry)
		c.memSet = make(map[string]map[string]time.Time)
	}
	return c
}

// Client 暴露原始客户端（限流、分布式锁等场景使用）；内存模式返回 nil。
func (c *Cache) Client() *redis.Client { return c.rdb }

// InMemory 是否为进程内缓存。
func (c *Cache) InMemory() bool { return c.rdb == nil }

func (c *Cache) key(k string) string { return c.prefix + k }

// Ping 探活。
func (c *Cache) Ping(ctx context.Context) error {
	if c.rdb == nil {
		return nil
	}
	return c.rdb.Ping(ctx).Err()
}

// Get 读取字符串，未命中返回 ("", false)。
func (c *Cache) Get(_ context.Context, k string) (string, bool) {
	if c.rdb != nil {
		v, err := c.rdb.Get(context.Background(), c.key(k)).Result()
		if err != nil {
			return "", false
		}
		return v, true
	}
	c.mu.RLock()
	e, ok := c.mem[c.key(k)]
	c.mu.RUnlock()
	if !ok || e.expired(time.Now()) {
		return "", false
	}
	return e.val, true
}

// Set 写入字符串。
func (c *Cache) Set(_ context.Context, k, v string, ttl time.Duration) error {
	if c.rdb != nil {
		return c.rdb.Set(context.Background(), c.key(k), v, ttl).Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := memEntry{val: v}
	if ttl > 0 {
		e.expireAt = time.Now().Add(ttl)
	}
	c.mem[c.key(k)] = e
	return nil
}

// SetNX 仅当 key 不存在时写入，用于幂等/防重。
func (c *Cache) SetNX(_ context.Context, k, v string, ttl time.Duration) (bool, error) {
	if c.rdb != nil {
		return c.rdb.SetNX(context.Background(), c.key(k), v, ttl).Result()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if e, ok := c.mem[c.key(k)]; ok && !e.expired(now) {
		return false, nil
	}
	e := memEntry{val: v}
	if ttl > 0 {
		e.expireAt = now.Add(ttl)
	}
	c.mem[c.key(k)] = e
	return true, nil
}

// Del 删除一个或多个 key。
func (c *Cache) Del(_ context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	if c.rdb != nil {
		real := make([]string, 0, len(keys))
		for _, k := range keys {
			real = append(real, c.key(k))
		}
		return c.rdb.Del(context.Background(), real...).Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		delete(c.mem, c.key(k))
		delete(c.memSet, c.key(k))
	}
	return nil
}

// Incr 自增并设置过期时间（首次写入时设置）。
func (c *Cache) Incr(_ context.Context, k string, ttl time.Duration) (int64, error) {
	if c.rdb != nil {
		ctx := context.Background()
		pipe := c.rdb.TxPipeline()
		incr := pipe.Incr(ctx, c.key(k))
		pipe.Expire(ctx, c.key(k), ttl)
		if _, err := pipe.Exec(ctx); err != nil {
			return 0, err
		}
		return incr.Val(), nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	e := c.mem[c.key(k)]
	var n int64
	if e.val != "" {
		_ = json.Unmarshal([]byte(e.val), &n)
	}
	n++
	e.val = jsonNumber(n)
	if e.expired(now) || e.expireAt.IsZero() {
		e.expireAt = now.Add(ttl)
	}
	c.mem[c.key(k)] = e
	return n, nil
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// GetInt 读取整数计数。
func (c *Cache) GetInt(_ context.Context, k string) int64 {
	s, ok := c.Get(context.Background(), k)
	if !ok {
		return 0
	}
	var n int64
	_ = json.Unmarshal([]byte(s), &n)
	return n
}

// Exists 判断 key 是否存在。
func (c *Cache) Exists(ctx context.Context, k string) bool {
	if c.rdb != nil {
		n, err := c.rdb.Exists(context.Background(), c.key(k)).Result()
		return err == nil && n > 0
	}
	_, ok := c.Get(ctx, k)
	return ok
}

// SetJSON 写入 JSON。
func (c *Cache) SetJSON(ctx context.Context, k string, v any, ttl time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Set(ctx, k, string(b), ttl)
}

// GetJSON 读取并反序列化，未命中返回 false。
func (c *Cache) GetJSON(ctx context.Context, k string, out any) bool {
	s, ok := c.Get(ctx, k)
	if !ok {
		return false
	}
	return json.Unmarshal([]byte(s), out) == nil
}

// Remember 缓存未命中时调用 loader 回源（带空值缓存防穿透）。
func (c *Cache) Remember(ctx context.Context, k string, ttl time.Duration, loader func() (string, error)) (string, error) {
	if v, ok := c.Get(ctx, k); ok {
		if v == emptyPlaceholder {
			return "", nil
		}
		return v, nil
	}
	v, err := loader()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", nil
		}
		return "", err
	}
	if v == "" {
		_ = c.Set(ctx, k, emptyPlaceholder, 60*time.Second)
		return "", nil
	}
	_ = c.Set(ctx, k, v, jitter(ttl))
	return v, nil
}

const emptyPlaceholder = "\x00nil"

// Lua 脚本：只有持有者 token 匹配时才续期/删除，避免"锁过期后被他人持有，却被前一个持有者误删"。
var (
	scriptExtend = redis.NewScript(`
if redis.call('get', KEYS[1]) == ARGV[1] then
  return redis.call('pexpire', KEYS[1], ARGV[2])
end
return 0`)
	scriptRelease = redis.NewScript(`
if redis.call('get', KEYS[1]) == ARGV[1] then
  return redis.call('del', KEYS[1])
end
return 0`)
)

// AcquireLock 抢占租约（SET NX + TTL）。返回 (是否抢到, error)。
func (c *Cache) AcquireLock(ctx context.Context, k, token string, ttl time.Duration) (bool, error) {
	if c.rdb != nil {
		return c.rdb.SetNX(context.Background(), c.key(k), token, ttl).Result()
	}
	return c.SetNX(ctx, k, token, ttl)
}

// ExtendLock 续期租约：仅当仍由 token 持有时生效（心跳续期用）。
func (c *Cache) ExtendLock(ctx context.Context, k, token string, ttl time.Duration) bool {
	if c.rdb != nil {
		n, err := scriptExtend.Run(context.Background(), c.rdb, []string{c.key(k)}, token, ttl.Milliseconds()).Int64()
		return err == nil && n == 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.mem[c.key(k)]
	if !ok || e.expired(time.Now()) || e.val != token {
		return false
	}
	e.expireAt = time.Now().Add(ttl)
	c.mem[c.key(k)] = e
	return true
}

// ReleaseLock 释放租约：仅当仍由 token 持有时删除（避免误删他人的锁）。
func (c *Cache) ReleaseLock(ctx context.Context, k, token string) bool {
	if c.rdb != nil {
		n, err := scriptRelease.Run(context.Background(), c.rdb, []string{c.key(k)}, token).Int64()
		return err == nil && n == 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.mem[c.key(k)]
	if !ok || e.expired(time.Now()) || e.val != token {
		return false
	}
	delete(c.mem, c.key(k))
	return true
}

// SetAdd 集合添加元素。
func (c *Cache) SetAdd(_ context.Context, k string, members ...string) error {
	if len(members) == 0 {
		return nil
	}
	if c.rdb != nil {
		args := make([]any, 0, len(members))
		for _, m := range members {
			args = append(args, m)
		}
		return c.rdb.SAdd(context.Background(), c.key(k), args...).Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	set := c.memSet[c.key(k)]
	if set == nil {
		set = make(map[string]time.Time)
		c.memSet[c.key(k)] = set
	}
	for _, m := range members {
		set[m] = time.Time{}
	}
	return nil
}

// SetMembers 集合元素列表。
func (c *Cache) SetMembers(ctx context.Context, k string) []string {
	if c.rdb != nil {
		return c.rdb.SMembers(context.Background(), c.key(k)).Val()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	set := c.memSet[c.key(k)]
	now := time.Now()
	out := make([]string, 0, len(set))
	for m, exp := range set {
		if !exp.IsZero() && now.After(exp) {
			delete(set, m)
			continue
		}
		out = append(out, m)
	}
	return out
}

// SetRemove 集合移除元素。
func (c *Cache) SetRemove(_ context.Context, k string, members ...string) error {
	if len(members) == 0 {
		return nil
	}
	if c.rdb != nil {
		args := make([]any, 0, len(members))
		for _, m := range members {
			args = append(args, m)
		}
		return c.rdb.SRem(context.Background(), c.key(k), args...).Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	set := c.memSet[c.key(k)]
	for _, m := range members {
		delete(set, m)
	}
	return nil
}

// jitter 给 TTL 加 ±10% 抖动，避免缓存同时到期引发雪崩。
func jitter(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return ttl
	}
	delta := int64(ttl) / 10
	if delta == 0 {
		return ttl
	}
	return ttl + time.Duration((int64(time.Now().UnixNano())%delta)-(delta/2))
}
