package main

import (
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
)

// recType 是 WAL 里单条记录的类型。
type recType byte

const (
	recSet    recType = 1 // 写入/覆盖一个 key
	recDel    recType = 2 // 删除一个 key
	recCommit recType = 3 // 事务提交标记
)

// record 是 WAL 的一条记录，落盘格式：
// [1B type][4B keylen][keylen B key][4B vallen][vallen B val][4B crc32]
// crc 覆盖前面除自身以外的全部字节，重放时可以丢掉损坏的尾部。
type record struct {
	typ recType
	key []byte
	val []byte
}

const walHeaderSize = 1 + 4 + 4 + 4 // type + keylen + vallen + crc 的固定部分占位（不含变长）

// encodeRecord 把一条记录写进 w，返回写入的字节数。
func encodeRecord(w io.Writer, r record) (int64, error) {
	keyLen := uint32(len(r.key))
	valLen := uint32(len(r.val))

	// 先算出除 crc 之外的负载
	var body []byte
	body = append(body, byte(r.typ))
	kb := make([]byte, 4)
	binary.BigEndian.PutUint32(kb, keyLen)
	body = append(body, kb...)
	body = append(body, r.key...)
	vb := make([]byte, 4)
	binary.BigEndian.PutUint32(vb, valLen)
	body = append(body, vb...)
	body = append(body, r.val...)

	crc := crc32.ChecksumIEEE(body)
	frame := make([]byte, 0, len(body)+4)
	frame = append(frame, body...)
	cb := make([]byte, 4)
	binary.BigEndian.PutUint32(cb, crc)
	frame = append(frame, cb...)

	n, err := w.Write(frame)
	return int64(n), err
}

// decodeRecord 从 r 读一条完整记录。遇到 EOF 或 crc 不匹配返回错误。
// 落盘布局是 [type][4B keylen][key][4B vallen][val][4B crc]，要按顺序分块读。
func decodeRecord(r io.Reader) (record, error) {
	var typBuf [1]byte
	if _, err := io.ReadFull(r, typBuf[:]); err != nil {
		return record{}, err
	}
	typ := recType(typBuf[0])

	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return record{}, err
	}
	keyLen := binary.BigEndian.Uint32(lenBuf[:])

	key := make([]byte, keyLen)
	if _, err := io.ReadFull(r, key); err != nil {
		return record{}, err
	}

	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return record{}, err
	}
	valLen := binary.BigEndian.Uint32(lenBuf[:])

	val := make([]byte, valLen)
	if _, err := io.ReadFull(r, val); err != nil {
		return record{}, err
	}

	// crc 覆盖上面除自身外的全部字节
	bodyWithoutCrc := make([]byte, 0, 1+4+len(key)+4+len(val))
	bodyWithoutCrc = append(bodyWithoutCrc, typBuf[:]...)
	bodyWithoutCrc = append(bodyWithoutCrc, lenBufFor(keyLen)...)
	bodyWithoutCrc = append(bodyWithoutCrc, key...)
	bodyWithoutCrc = append(bodyWithoutCrc, lenBufFor(valLen)...)
	bodyWithoutCrc = append(bodyWithoutCrc, val...)

	crcBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, crcBuf); err != nil {
		return record{}, err
	}
	want := binary.BigEndian.Uint32(crcBuf)
	if crc32.ChecksumIEEE(bodyWithoutCrc) != want {
		return record{}, io.ErrUnexpectedEOF
	}

	return record{typ: typ, key: key, val: val}, nil
}

// lenBufFor 把 uint32 编码成 4 字节大端，给 crc 计算用。
func lenBufFor(n uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, n)
	return b
}

// wal 是预写日志的句柄，写的时候同步 fsync 保证持久化。
type wal struct {
	f    *os.File
	path string
}

func openWAL(path string) (*wal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	return &wal{f: f, path: path}, nil
}

// append 写一条记录并 fsync，保证崩溃后可恢复。
func (w *wal) append(r record) error {
	if _, err := encodeRecord(w.f, r); err != nil {
		return err
	}
	return w.f.Sync()
}

func (w *wal) close() error {
	return w.f.Close()
}
