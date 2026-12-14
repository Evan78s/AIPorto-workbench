package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"aiporto/internal/auth"
	"aiporto/internal/config"
	"aiporto/internal/metering"
	"aiporto/internal/proxy"
	"aiporto/internal/quota"
	"aiporto/internal/routing"
	"aiporto/internal/server"
	"aiporto/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.New(ctx, cfg)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	reporter := metering.New(st.PG, cfg.MeteringBatchSize, cfg.MeteringFlush)
	reporter.Start(ctx)

	authn := auth.New(st, cfg.KeyPepper, cfg.AuthCacheTTL)
	limiter := quota.New(st.RDB)
	router := routing.New(st.PG, cfg.MasterKey, cfg.RouteCacheTTL,
		cfg.PricingFallbackMultiplier, cfg.PricingBaseCostPer1M, cfg.AutoRouteEnabled)
	log.Printf("pricing fallback: multiplier>=%.4g, cost base %.4g yuan/million credits",
		cfg.PricingFallbackMultiplier, cfg.PricingBaseCostPer1M)
	log.Printf("auto route: enabled=%v (alias %q, endpoint kinds %v)",
		cfg.AutoRouteEnabled, routing.AutoAliasName, routing.SupportedModalities())
	// 将来在 internal/server/server.go 适配音频 / 视频输入端点时，
	// 于本文件构造 router 之后调用一次 routing.EnableModalities(modality.Audio, modality.Video)
	// 登记能力即可：后台新增模型的候选入队本就是数据驱动的，登记后 auto 会自动把它们
	// 纳入覆盖匹配，不必改动 internal/routing/auto.go 的挑选逻辑或计费链路。

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   50,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true,
		ResponseHeaderTimeout: cfg.UpstreamHeaderTimeout,
		ForceAttemptHTTP2:     true,
	}
	// 不设置 Client.Timeout，否则会切断长 SSE 流；由 context 与响应头超时控制。
	client := &http.Client{Transport: transport}

	handler := proxy.New(authn, limiter, router, reporter, client)
	srv := server.New(cfg.ListenAddr, handler, st, cfg)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("shutting down")
		shutdownCtx, done := context.WithTimeout(context.Background(), 15*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		done()
		cancel()
	}()

	log.Printf("aiporto listening on %s", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve: %v", err)
	}
	reporter.Stop()
	log.Printf("stopped; dropped usage records: %d", reporter.Dropped())
}
