# nofx-hl — Hyperliquid 双轨主观量化 Agent 自动交易引擎

基于 `nofx` 彻底推倒重构的单人 Hyperliquid 专用版本：砍掉了 9 家非 Hyperliquid 交易所、收费数据源、商业支付路由、多用户后台与旧版 4,000+ 行“祈祷大模型自觉”的提示词，只保留并升级了 `go-hyperliquid` 执行层、`mcp` 多模型客户端与高精度十进制风控核心。

> **安全提示（Fork 隔离）**：本仓库已初始化为独立的本地 Git 仓库，**未绑定任何指向 `nofxaios/nofx` 原仓库的远端地址**。如需推送到你自己的 GitHub Fork，请执行：
> ```bash
> git remote add origin git@github.com:<你的用户名>/nofx.git
> git push -u origin main
> ```

## 核心目录结构
- `pkg/data/`：纯公开免费数据层（Hyperliquid `metaAndAssetCtxs`/`candleSnapshot`/`l2Book`/`fundingHistory`、开源清算热力磁铁估算、Stockbee MM T2108 + Crypto-T2108 双宽度引擎、双源新闻防假消息核验）
- `pkg/quant/`：15 大量化与微观结构模型、20 周中轨分水岭、严格非重绘 HL/LH 状态机、88% 确定性过滤门控、薄盘妖币黑名单、Q4 短多白名单与 ~693-token 状态向量
- `pkg/risk/`：独立于大模型之外的硬编码物理防火墙（有效止损五标准、0.75x ATR 防扫缓冲 + 清算墙避让、`math/big.Rat` 精确反算张数、双轨物理隔离、轨道 B 连亏 3 笔/-0.75% UTC 0:00 锁仓、-5%/-8%/-15% 阶梯回撤熔断、非重绘 HL 阶梯移损、毫秒级快路径中断）
- `pkg/agent/`：异构双 Agent 裁判（路径依赖主策略 Agent + 物理隔离盲测红队 Agent），支持 Prompt Caching，硬拦截无触发路径/无证伪位的静态方向输出
- `pkg/exec/`：Hyperliquid 双独立钱包/子账户物理隔离路由、确定性 `cloid` 防重、轨道 A 原生 TWAP / Almgren-Chriss 拆单、轨道 B Post-Only Maker (`Alo`)
- `cmd/nofx-hl/`：极简单人命令行引擎（`scan` / `status` / `testnet-check`）
- `cmd/benchmark/`：实证压测、6 大极端行情回放、Hyperliquid Testnet 实时闭环与 Token 成本对比脚本

## 快速运行
```bash
# 1. 运行单元测试
go test -v ./...

# 2. Hyperliquid Testnet 公开盘口与 cloid 闭环检查
go run ./cmd/nofx-hl -mode testnet-check -testnet=true

# 3. 实时扫描市场与计算 Crypto-T2108 宽度
go run ./cmd/nofx-hl -mode scan -testnet=false

# 4. 复现全部 6,000 次蒙特卡洛压测、6 大极端事件回放、Testnet 闭环与成本对比
go run ./cmd/benchmark

# 5. 接入你自己的 Testnet/实盘 API Agent 私钥与模型 Key
cp .env.example .env
# 编辑 .env 填入 HL_TRACK_A_* / HL_TRACK_B_* 及大模型 Key（切勿提交 .env）
```
