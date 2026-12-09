package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"

	"webgeminicoding/internal/bridge"
)

func main() {
	base, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	dir := flag.String("data", filepath.Join(base, "WebGeminiCoding"), "配置与密钥保存目录，不可放在对外开放的工作区内")
	ngrok := flag.Bool("ngrok", false, "自动检查/下载并启动 ngrok，保存公网地址后启动项目")
	flag.Parse()
	s, err := bridge.OpenStore(*dir)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("WebGeminiCoding 0.6.0\nAdmin UI / 管理页：http://%s\nMCP: http://%s/mcp\nAdmin key / 管理密钥：%s\nPrivate data / 配置目录：%s\nForward only the MCP port. / 请只把 MCP 端口转发到公网。\n", s.Config().AdminListen, s.Config().Listen, s.Secrets().Admin, s.Dir)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	app := bridge.NewApp(s)
	if *ngrok {
		err = app.RunWithNgrok(ctx, os.Stdout)
	} else {
		err = app.Run(ctx)
	}
	if err != nil {
		log.Fatal(err)
	}
}
