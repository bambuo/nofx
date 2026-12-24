package coinank_api

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx/provider/coinank/coinank_enum"
	"testing"
	"time"
)

func TestDepthWs(t *testing.T) {
	ctx := context.TODO()
	ws, err := DepthWsConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for tickers := range ws.DepthV3Ch {
			msg, err := json.Marshal(tickers)
			if err != nil {
				fmt.Println("JSON 错误：", err)
			}
			fmt.Println(string(msg))
		}
		fmt.Println("DepthV3Ch 已关闭")
	}()
	err = ws.Subscribe("BTCUSDT", coinank_enum.Binance, "0.1")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("订阅成功")
	time.Sleep(10 * time.Second)
	err = ws.UnSubscribe("BTCUSDT", coinank_enum.Binance, "0.1")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("取消订阅成功")
	time.Sleep(10 * time.Second)
	ws.Close()
	fmt.Println("取消成功")
}
