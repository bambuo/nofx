package coinank_api

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx/provider/coinank/coinank_enum"
	"testing"
	"time"
)

func TestKlineWs(t *testing.T) {
	ctx := context.TODO()
	ws, err := WsConn(ctx, true, true)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for tickers := range ws.TickersCh {
			msg, err := json.Marshal(tickers)
			if err != nil {
				fmt.Println("JSON 错误：", err)
			}
			fmt.Println(string(msg))
		}
		fmt.Println("tickersCh 已关闭")
	}()
	go func() {
		for kline := range ws.KlineCh {
			msg, err := json.Marshal(kline)
			if err != nil {
				fmt.Println("JSON 错误：", err)
			}
			fmt.Println(string(msg))
		}
		fmt.Println("kline 已关闭")
	}()
	err = ws.Subscribe("BTCUSDT", coinank_enum.Binance, coinank_enum.Minute1)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("订阅成功")
	time.Sleep(10 * time.Second)
	err = ws.UnSubscribe("BTCUSDT", coinank_enum.Binance, coinank_enum.Minute1)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("取消订阅成功")
	time.Sleep(10 * time.Second)
	err = ws.Subscribe("BTCUSDT", coinank_enum.Binance, coinank_enum.Hour1)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("重新订阅成功")
	time.Sleep(10 * time.Second)
	ws.Close()
	fmt.Println("取消成功")
	time.Sleep(10 * time.Second)
	fmt.Println("全部成功")
}
