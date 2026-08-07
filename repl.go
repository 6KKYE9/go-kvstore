package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// repl 是简单的命令行交互界面。支持：
//
//	set <key> <value>
//	get <key>
//	del <key>
//	keys
//	compact
//	stats
//	txn <k1> <v1> <k2> <v2> ...   一次性事务写入（偶数个参数）
//	exit
func repl(eng *Engine) {
	sc := bufio.NewScanner(os.Stdin)
	fmt.Println("go-kvstore 交互模式，输入 help 看命令，exit 退出")
	for {
		fmt.Print("kv> ")
		if !sc.Scan() {
			return
		}
		line := strings.TrimSpace(sc.Text())
		// 兼容从带 BOM 的文件重定向进来的情况
		line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, " ", 3)
		cmd := fields[0]
		switch cmd {
		case "set":
			if len(fields) < 3 {
				fmt.Println("用法：set <key> <value>")
				continue
			}
			if err := eng.Put(fields[1], []byte(fields[2])); err != nil {
				fmt.Println("错误：", err)
			} else {
				fmt.Println("OK")
			}
		case "get":
			if len(fields) < 2 {
				fmt.Println("用法：get <key>")
				continue
			}
			val, ok, err := eng.Get(fields[1])
			if err != nil {
				fmt.Println("错误：", err)
			} else if !ok {
				fmt.Println("(空)")
			} else {
				fmt.Println(string(val))
			}
		case "del":
			if len(fields) < 2 {
				fmt.Println("用法：del <key>")
				continue
			}
			if err := eng.Delete(fields[1]); err != nil {
				fmt.Println("错误：", err)
			} else {
				fmt.Println("OK")
			}
		case "keys":
			for _, k := range eng.Keys() {
				fmt.Println(k)
			}
		case "compact":
			n, err := eng.Compact()
			if err != nil {
				fmt.Println("错误：", err)
			} else {
				fmt.Printf("压缩完成，保留 %d 个 key\n", n)
			}
		case "stats":
			for k, v := range eng.Stats() {
				fmt.Printf("%s = %v\n", k, v)
			}
		case "txn":
			// 把 txn 之后所有参数当成 key value 对，需要偶数个
			parts := strings.Fields(line)[1:]
			if len(parts)%2 != 0 {
				fmt.Println("txn 需要偶数个 参数（key value 对）")
				continue
			}
			tx := eng.Begin()
			for i := 0; i < len(parts); i += 2 {
				tx.Put(parts[i], []byte(parts[i+1]))
			}
			if err := tx.Commit(); err != nil {
				fmt.Println("事务失败：", err)
			} else {
				fmt.Printf("事务提交成功，%d 个写入\n", len(parts)/2)
			}
		case "help":
			fmt.Println("set/get/del/keys/compact/stats/txn/exit")
		case "exit", "quit":
			return
		default:
			fmt.Println("未知命令：", cmd)
		}
	}
}
