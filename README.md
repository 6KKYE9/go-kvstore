# go-kvstore

想搞懂 KV 数据库内部怎么写的——WAL、过期清理、持久化，光看文章不过瘾，自己撸一个。

一个用 Go 标准库写的**嵌入式存储引擎**，实现了生产级 KV 数据库的核心机制：

- **WAL 预写日志**：写入先落盘并 `fsync`，崩溃后靠重放恢复，绝不丢已提交的数据
- **内存索引**：`map[key] -> entry`，读走内存，O(1) 查找
- **CRC 校验**：每条 WAL 记录带 crc32，重放时自动忽略尾部半截损坏记录
- **事务**：`Begin / Put / Delete / Commit / Rollback`，提交前对外不可见，原子生效
- **数据压缩（Compaction）**：把历史版本和已删除项重写掉，控制 WAL 无限增长
- **双接口**：HTTP REST 服务 + 命令行 REPL，二选一

零依赖，只有 Go 标准库。

## 构建与运行

```bash
go build -o kvstore .
# 交互模式
./kvstore -db ./data
# HTTP 服务模式
./kvstore -db ./data -addr :8080
```

## HTTP 接口

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/kv/{key}` | 取值（body 为值） |
| PUT | `/kv/{key}` | 写入（body 为值） |
| DELETE | `/kv/{key}` | 删除 |
| GET | `/keys` | 列出全部 key |
| GET | `/stats` | 运行统计 |
| POST | `/compact` | 手动触发压缩 |

```bash
curl -X PUT -d 'hello' localhost:8080/kv/greet
curl localhost:8080/kv/greet
```

## 命令行

```
kv> set user:1 alice
OK
kv> get user:1
alice
kv> txn user:2 bob user:3 carol
事务提交成功，2 个写入
kv> keys
user:1
user:2
user:3
kv> compact
压缩完成，保留 3 个 key
```

## 持久化与崩溃恢复

进程退出后，`./data/wal.log` 里保留了全部已提交操作。下次 `Open` 会按序重放，
遇到 crc 不匹配的尾部（比如写到一半被 kill）直接丢弃，保证数据自洽。

## 代码结构

| 文件 | 作用 |
|------|------|
| `wal.go`   | WAL 记录的二进制编码/解码、crc32 校验、文件句柄 |
| `engine.go`| 引擎本体：索引、Get/Put/Delete、重放、压缩、统计 |
| `txn.go`   | 事务：内存累积、提交时批量落盘 + commit 标记 |
| `server.go`| HTTP REST 服务 |
| `repl.go`  | 命令行交互 |
| `main.go`  | 入口与参数 |

## 测试

```bash
go test ./...
```

覆盖基础读写删、持久化重放、压缩、事务提交/回滚、WAL 尾部损坏容错，以及 WAL 编解码往返。
