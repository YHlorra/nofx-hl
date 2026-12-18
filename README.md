# nofx-hl 鈥?Hyperliquid 鍙岃建涓昏閲忓寲 Agent 鑷姩浜ゆ槗寮曟搸

鍩轰簬 `nofx` 褰诲簳鎺ㄥ€掗噸鏋勭殑鍗曚汉 Hyperliquid 涓撶敤鐗堟湰锛氱爫鎺変簡 9 瀹堕潪 Hyperliquid 浜ゆ槗鎵€銆佹敹璐规暟鎹簮銆佸晢涓氭敮浠樿矾鐢便€佸鐢ㄦ埛鍚庡彴涓庢棫鐗?4,000+ 琛屸€滅绁峰ぇ妯″瀷鑷鈥濈殑鎻愮ず璇嶏紝鍙繚鐣欏苟鍗囩骇浜?`go-hyperliquid` 鎵ц灞傘€乣mcp` 澶氭ā鍨嬪鎴风涓庨珮绮惧害鍗佽繘鍒堕鎺ф牳蹇冦€?
> **瀹夊叏鎻愮ず锛團ork 闅旂锛?*锛氭湰浠撳簱宸插垵濮嬪寲涓虹嫭绔嬬殑鏈湴 Git 浠撳簱锛?*鏈粦瀹氫换浣曟寚鍚?`nofxaios/nofx` 鍘熶粨搴撶殑杩滅鍦板潃**銆傚闇€鎺ㄩ€佸埌浣犺嚜宸辩殑 GitHub Fork锛岃鎵ц锛?> ```bash
> git remote add origin git@github.com:<浣犵殑鐢ㄦ埛鍚?/nofx.git
> git push -u origin main
> ```

## 鏍稿績鐩綍缁撴瀯
- `pkg/data/`锛氱函鍏紑鍏嶈垂鏁版嵁灞傦紙Hyperliquid `metaAndAssetCtxs`/`candleSnapshot`/`l2Book`/`fundingHistory`銆佸紑婧愭竻绠楃儹鍔涚閾佷及绠椼€丼tockbee MM T2108 + Crypto-T2108 鍙屽搴﹀紩鎿庛€佸弻婧愭柊闂婚槻鍋囨秷鎭牳楠岋級
- `pkg/quant/`锛?5 澶ч噺鍖栦笌寰缁撴瀯妯″瀷銆?0 鍛ㄤ腑杞ㄥ垎姘村箔銆佷弗鏍奸潪閲嶇粯 HL/LH 鐘舵€佹満銆?8% 纭畾鎬ц繃婊ら棬鎺с€佽杽鐩樺甯侀粦鍚嶅崟銆丵4 鐭鐧藉悕鍗曚笌 ~693-token 鐘舵€佸悜閲?- `pkg/risk/`锛氱嫭绔嬩簬澶фā鍨嬩箣澶栫殑纭紪鐮佺墿鐞嗛槻鐏锛堟湁鏁堟鎹熶簲鏍囧噯銆?.75x ATR 闃叉壂缂撳啿 + 娓呯畻澧欓伩璁┿€乣math/big.Rat` 绮剧‘鍙嶇畻寮犳暟銆佸弻杞ㄧ墿鐞嗛殧绂汇€佽建閬?B 杩炰簭 3 绗?-0.75% UTC 0:00 閿佷粨銆?5%/-8%/-15% 闃舵鍥炴挙鐔旀柇銆侀潪閲嶇粯 HL 闃舵绉绘崯銆佹绉掔骇蹇矾寰勪腑鏂級
- `pkg/agent/`锛氬紓鏋勫弻 Agent 瑁佸垽锛堣矾寰勪緷璧栦富绛栫暐 Agent + 鐗╃悊闅旂鐩叉祴绾㈤槦 Agent锛夛紝鏀寔 Prompt Caching锛岀‖鎷︽埅鏃犺Е鍙戣矾寰?鏃犺瘉浼綅鐨勯潤鎬佹柟鍚戣緭鍑?- `pkg/exec/`锛欻yperliquid 鍙岀嫭绔嬮挶鍖?瀛愯处鎴风墿鐞嗛殧绂昏矾鐢便€佺‘瀹氭€?`cloid` 闃查噸銆佽建閬?A 鍘熺敓 TWAP / Almgren-Chriss 鎷嗗崟銆佽建閬?B Post-Only Maker (`Alo`)
- `cmd/nofx-hl/`锛氭瀬绠€鍗曚汉鍛戒护琛屽紩鎿庯紙`scan` / `status` / `testnet-check`锛?- `cmd/benchmark/`锛氬疄璇佸帇娴嬨€? 澶ф瀬绔鎯呭洖鏀俱€丠yperliquid Testnet 瀹炴椂闂幆涓?Token 鎴愭湰瀵规瘮鑴氭湰

## 蹇€熻繍琛?```bash
# 1. 杩愯鍗曞厓娴嬭瘯
go test -v ./...

# 2. Hyperliquid Testnet 鍏紑鐩樺彛涓?cloid 闂幆妫€鏌?go run ./cmd/nofx-hl -mode testnet-check -testnet=true

# 3. 瀹炴椂鎵弿甯傚満涓庤绠?Crypto-T2108 瀹藉害
go run ./cmd/nofx-hl -mode scan -testnet=false

# 4. 澶嶇幇鍏ㄩ儴 6,000 娆¤挋鐗瑰崱娲涘帇娴嬨€? 澶ф瀬绔簨浠跺洖鏀俱€乀estnet 闂幆涓庢垚鏈姣?go run ./cmd/benchmark

# 5. 鎺ュ叆浣犺嚜宸辩殑 Testnet/瀹炵洏 API Agent 绉侀挜涓庢ā鍨?Key
cp .env.example .env
# 缂栬緫 .env 濉叆 HL_TRACK_A_* / HL_TRACK_B_* 鍙婂ぇ妯″瀷 Key锛堝垏鍕挎彁浜?.env锛?```
