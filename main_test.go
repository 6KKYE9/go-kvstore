package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func tempEngine(t *testing.T) *Engine {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "db")
	e, err := Open(dir)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestPutGetDelete(t *testing.T) {
	e := tempEngine(t)
	if err := e.Put("name", []byte("gopher")); err != nil {
		t.Fatal(err)
	}
	v, ok, _ := e.Get("name")
	if !ok || string(v) != "gopher" {
		t.Fatalf("取值错误: %q %v", v, ok)
	}
	if err := e.Delete("name"); err != nil {
		t.Fatal(err)
	}
	_, ok, _ = e.Get("name")
	if ok {
		t.Fatal("删除后还能取到")
	}
}

func TestPersistenceReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	e, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.Put("a", []byte("1"))
	e.Put("b", []byte("2"))
	e.Put("a", []byte("99")) // 覆盖
	e.Delete("b")
	e.Close()

	// 重新打开，应当从 WAL 重放出最新状态
	e2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	v, ok, _ := e2.Get("a")
	if !ok || string(v) != "99" {
		t.Fatalf("重放后 a 应为 99，实际 %q", v)
	}
	_, ok, _ = e2.Get("b")
	if ok {
		t.Fatal("b 被删，重放后不应存在")
	}
}

func TestCompact(t *testing.T) {
	e := tempEngine(t)
	for i := 0; i < 50; i++ {
		e.Put("k", []byte("同一个key反复写，制造大量历史版本"))
	}
	// 压缩后应只剩 1 个有效 key
	n, err := e.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("压缩后应保留 1 个 key，实际 %d", n)
	}
	// 压缩后重新打开仍然正确
	dir := e.dir
	e.Close()
	e2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	v, ok, _ := e2.Get("k")
	if !ok || string(v) != "同一个key反复写，制造大量历史版本" {
		t.Fatalf("压缩后取值错误: %q", v)
	}
}

func TestTxnCommit(t *testing.T) {
	e := tempEngine(t)
	tx := e.Begin()
	tx.Put("x", []byte("10"))
	tx.Put("y", []byte("20"))
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	v, ok, _ := e.Get("x")
	if !ok || string(v) != "10" {
		t.Fatalf("事务提交后 x 应为 10，实际 %q", v)
	}
}

func TestTxnRollback(t *testing.T) {
	e := tempEngine(t)
	e.Put("z", []byte("origin"))
	tx := e.Begin()
	tx.Put("z", []byte("changed"))
	tx.Delete("z")
	tx.Rollback()
	v, ok, _ := e.Get("z")
	if !ok || string(v) != "origin" {
		t.Fatalf("回滚后 z 应仍是 origin，实际 %q", v)
	}
}

func TestWALCorruptionTail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	e, _ := Open(dir)
	e.Put("good", []byte("value"))
	e.Close()

	// 在 WAL 末尾追加半条损坏数据，模拟崩溃残留
	f, _ := os.OpenFile(filepath.Join(dir, "wal.log"), os.O_APPEND|os.O_WRONLY, 0644)
	f.Write([]byte{1, 0, 0, 0, 0}) // 不完整记录
	f.Close()

	e2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	v, ok, _ := e2.Get("good")
	if !ok || string(v) != "value" {
		t.Fatalf("损坏尾部应被忽略，good 仍应为 value，实际 %q", v)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	recs := []record{
		{typ: recSet, key: []byte("k1"), val: []byte("hello 世界")},
		{typ: recDel, key: []byte("k2")},
		{typ: recCommit},
	}
	for _, r := range recs {
		if _, err := encodeRecord(&buf, r); err != nil {
			t.Fatal(err)
		}
	}
	// 逐条读回，crc 必须全对
	for i, want := range recs {
		got, err := decodeRecord(&buf)
		if err != nil {
			t.Fatalf("第 %d 条解码失败: %v", i, err)
		}
		if got.typ != want.typ || string(got.key) != string(want.key) || string(got.val) != string(want.val) {
			t.Fatalf("第 %d 条解码结果不一致: %+v vs %+v", i, got, want)
		}
	}
}

func TestHTTPServer(t *testing.T) {
	e := tempEngine(t)
	srv := httptest.NewServer(e.Handler())
	defer srv.Close()

	// PUT 写入
	put, _ := http.NewRequest(http.MethodPut, srv.URL+"/kv/name", bytes.NewBufferString("gopher"))
	resp, err := http.DefaultClient.Do(put)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT 失败: %v %v", err, resp)
	}

	// GET 读出
	resp, err = http.Get(srv.URL + "/kv/name")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "gopher" {
		t.Fatalf("GET 值错误: %q", body)
	}

	// GET 不存在的 key 应 404
	resp, _ = http.Get(srv.URL + "/kv/missing")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的 key 应 404，实际 %d", resp.StatusCode)
	}

	// DELETE
	del, _ := http.NewRequest(http.MethodDelete, srv.URL+"/kv/name", nil)
	resp, err = http.DefaultClient.Do(del)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE 失败: %v %v", err, resp)
	}
	_, ok, _ := e.Get("name")
	if ok {
		t.Fatal("DELETE 后还能取到")
	}

	// keys 列表
	resp, _ = http.Get(srv.URL + "/keys")
	var keys []string
	json.NewDecoder(resp.Body).Decode(&keys)
	resp.Body.Close()
	if len(keys) != 0 {
		t.Fatalf("删除后 keys 应为空，实际 %v", keys)
	}
}
