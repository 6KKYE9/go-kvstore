package main

import "fmt"

// Txn 是一个内存里累积操作的事务，Commit 时一次性顺序写入 WAL 并落 commit 标记。
// 在 Commit 成功之前，引擎对外看不到这批改动；Rollback 直接丢弃，保证原子可见性。
type Txn struct {
	eng  *Engine
	ops  []record
	done bool
}

// Begin 开一个事务。
func (e *Engine) Begin() *Txn {
	return &Txn{eng: e}
}

// Put 在事务内写入，暂不落盘。
func (t *Txn) Put(key string, val []byte) {
	t.ops = append(t.ops, record{typ: recSet, key: []byte(key), val: append([]byte(nil), val...)})
}

// Delete 在事务内删除，暂不落盘。
func (t *Txn) Delete(key string) {
	t.ops = append(t.ops, record{typ: recDel, key: []byte(key)})
}

// Commit 把累积的操作顺序写入 WAL（每条 fsync），最后写 commit 标记，
// 再更新内存索引。整个过程中途失败则部分写入会在重放时被忽略（因为没有 commit 标记）。
func (t *Txn) Commit() error {
	if t.done {
		return fmt.Errorf("事务已结束")
	}
	t.done = true

	t.eng.mu.Lock()
	defer t.eng.mu.Unlock()

	for _, op := range t.ops {
		if err := t.eng.wal.append(op); err != nil {
			return err
		}
		switch op.typ {
		case recSet:
			t.eng.idx[string(op.key)] = &entry{val: append([]byte(nil), op.val...), deleted: false}
			t.eng.putCnt++
		case recDel:
			if en, ok := t.eng.idx[string(op.key)]; ok {
				en.deleted = true
			} else {
				t.eng.idx[string(op.key)] = &entry{deleted: true}
			}
			t.eng.delCnt++
		}
	}
	// commit 标记：重放时遇到它才认为这批操作完整生效
	if err := t.eng.wal.append(record{typ: recCommit}); err != nil {
		return err
	}
	return nil
}

// Rollback 丢弃事务，什么也不写。
func (t *Txn) Rollback() {
	t.done = true
	t.ops = nil
}
