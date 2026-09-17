// ftps-server：单端口 FTP/FTPS/SFTP 文件服务器命令行工具。
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"ftps-server/internal/config"
	"ftps-server/internal/server"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ftps-server:", err)
		os.Exit(2)
	}
}

func run() error {
	cfg, err := config.Parse(os.Args[1:])
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	ins, err := server.Start(cfg)
	if err != nil {
		return err
	}
	defer ins.Stop()
	fmt.Println("服务已启动，按 Ctrl+C 退出")

	// Ctrl+C / SIGTERM 时优雅退出。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)

	waitErr := make(chan error, 1)
	go func() { waitErr <- ins.Wait() }()

	select {
	case err := <-waitErr:
		return err
	case <-sig:
		fmt.Println("收到退出信号，正在关闭…")
		return nil
	}
}
