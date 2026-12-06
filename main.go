// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Stdin, os.Stdout); err != nil {
		// 诊断信息中不记录 SDP、媒体载荷、凭据或网络输入内容。
		fmt.Fprintln(os.Stderr, "media-rtc:", err)
		os.Exit(1)
	}
}
