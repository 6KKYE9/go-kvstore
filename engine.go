package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// entry 是内存索引里的一条，记录当前值和是否被删。
// 压缩时只保留 deleted=false 的条目，过期版本直接丢弃。
type entry struct {
	val     []byte
	deleted bool
}

// Engine 是存储引擎本体：一个 WAL 文件 + 一份内存索引。
// 读走内存索引，写先落 WAL 再更新内存，保证崩溃后能靠 WAL 重放恢复。
type Engine struct {
	mu     sync.RWMutex
	dir    string
	wal    *wal
	idx    map[string]*entry
	putCnt uint64
	delCnt uint64
}

// Open 打开（或创建）一个引擎目录，并回放 WAL 重建索引。
func Open(dir string) (*Engine, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	walPath := filepath.Join(dir, "wal.log")
	w, err := openWAL(walPath)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		dir: dir,
		wal: w,
		idx: map[string]*entry{},
	}
	if err := e.replay(); err != nil {
		w.close()
		return nil, err
	}
	return e, nil
}

// replay 从头读 WAL，把每条记录应用到内存索引。crc 不对的尾部直接忽略。
func (e *Engine) replay() error {
	f, err := os.Open(e.wal.path)
	if err != nil {
		return err
	}
	defer f.Close()

	for {
		rec, err := decodeRecord(f)
		if err != nil {
			// 正常的文件结尾，或尾部半条损坏记录：停止重放
			break
		}
		key := string(rec.key)
		switch rec.typ {
		case recSet:
			e.idx[key] = &entry{val: append([]byte(nil), rec.val...), deleted: false}
		case recDel:
			e.idx[key] = &entry{deleted: true}
		case recCommit:
			// 标记型记录，重放时无需额外动作
		}
	}
	return nil
}

// Put 写入/覆盖一个 key，先落 WAL 再更新内存。
func (e *Engine) Put(key string, val []byte) error {
	if key == "" {
		return fmt.Errorf("key 不能为空")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.wal.append(record{typ: recSet, key: []byte(key), val: append([]byte(nil), val...)}); err != nil {
		return err
	}
	e.idx[key] = &entry{val: append([]byte(nil), val...), deleted: false}
	e.putCnt++
	return nil
}

// Get 读取一个 key，返回值和是否存在。
func (e *Engine) Get(key string) ([]byte, bool, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	en, ok := e.idx[key]
	if !ok || en.deleted {
		return nil, false, nil
	}
	return append([]byte(nil), en.val...), true, nil
}

// Delete 删除一个 key。
func (e *Engine) Delete(key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.wal.append(record{typ: recDel, key: []byte(key)}); err != nil {
		return err
	}
	if en, ok := e.idx[key]; ok {
		en.deleted = true
	} else {
		e.idx[key] = &entry{deleted: true}
	}
	e.delCnt++
	return nil
}

// Compact 把当前有效数据重写到一个新的 WAL，丢弃历史版本和已删除项。
// 做法是：开临时文件写有效条目，fsync 后原子替换，再重建句柄。
func (e *Engine) Compact() (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// 收集有效 key，排序保证压缩后文件稳定可复现
	keys := make([]string, 0, len(e.idx))
	for k, en := range e.idx {
		if !en.deleted {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	tmp := e.wal.path + ".compact.tmp"
	tf, err := os.OpenFile(tmp, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0644)
	if err != nil {
		return 0, err
	}
	for _, k := range keys {
		rec := record{typ: recSet, key: []byte(k), val: e.idx[k].val}
		if _, err := encodeRecord(tf, rec); err != nil {
			tf.Close()
			os.Remove(tmp)
			return 0, err
		}
	}
	if err := tf.Sync(); err != nil {
		tf.Close()
		os.Remove(tmp)
		return 0, err
	}
	tf.Close()

	// 原子替换：旧 WAL 关闭后改名
	e.wal.close()
	if err := os.Rename(tmp, e.wal.path); err != nil {
		return 0, err
	}
	newW, err := openWAL(e.wal.path)
	if err != nil {
		return 0, err
	}
	e.wal = newW
	return len(keys), nil
}

// Keys 列出所有有效 key。
func (e *Engine) Keys() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.idx))
	for k, en := range e.idx {
		if !en.deleted {
			out = append(out, k)
		}
	}
	return out
}

// Stats 返回基本统计。
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()
	live := 0
	for _, en := range e.idx {
		if !en.deleted {
			live++
		}
	}
	return map[string]interface{}{
		"dir":     e.dir,
		"keys":    live,
		"puts":    e.putCnt,
		"deletes": e.delCnt,
	}
}

// Close 关闭引擎。
func (e *Engine) Close() error {
	return e.wal.close()
}
