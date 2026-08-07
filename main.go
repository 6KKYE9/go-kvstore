package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	dbDir := flag.String("db", "data", "数据库目录")
	addr := flag.String("addr", "", "HTTP 监听地址，例如 :8080；不填则进入交互模式")
	flag.Parse()

	eng, err := Open(*dbDir)
	if err != nil {
		fmt.Println("打开数据库失败：", err)
		os.Exit(1)
	}
	defer eng.Close()

	if *addr != "" {
		if err := startServer(eng, *addr); err != nil {
			fmt.Println("服务退出：", err)
			os.Exit(1)
		}
		return
	}
	repl(eng)
}
