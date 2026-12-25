# rollcue

REGZA 43M550M 向けの AirPlay 映像送出キュー。YouTube の単一動画またはローカル素材を CLI・スマホから追加し、デーモンが既定で次の1件を先読みします。通常の曲送りとスキップでは **Doubletake の送信セッションを維持**します。

**今回の診断・先読み切替の検証はローカルのみ。** 2026-12-24 の実機再生で報告された途切れの原因・改善は未確認です。起動時は空キュー。明示的な `--live` と素材投入の両方がなければ受信機には接続しません。

## まずドライラン

Linux、Go 1.26.8+、FFmpeg 8+（ffprobe、libx264、AAC）を使用します。外部サイト・資格情報・Doubletake 不要。dry-run でも実際に素材を準備し、ペーシングした TS をローカルで破棄します。

```sh
make build && make test       # bin/rollcue を生成、go test -race ./...
# 任意：テスト用の短い動画を手元で生成
ffmpeg -f lavfi -i testsrc2=s=320x180:r=30 -t 5 -c:v libx264 clip.mp4
bin/rollcue serve --dry-run    # 端末 A。無指定でも offline
```

```sh
# 端末 B。同じユーザー・XDG 環境で実行
bin/rollcue play ./clip.mp4
bin/rollcue add ./clip.mp4
bin/rollcue watch             # SSE。Ctrl-C で購読のみ終了
bin/rollcue stop
```

| コマンド | 効果 |
|---|---|
| `add SOURCE` / `play SOURCE` | FIFO に追加（空なら開始）／現曲と待ち列を置換。ファイルは CLI のカレントディレクトリ基準。live では引用した HTTPS YouTube 動画 URL も可 |
| `status` / `queue` / `watch` | JSON スナップショット／同じキュー表示／SSE。`elapsed_s` はペーサ起動からの概算、`sessions` は送信器の起動数でハンドシェイクの成功数ではない |
| `skip` / `stop` | 現曲を除外／全キューと送出・準備を中止。どちらもデーモンは残る |
| `rm ID` / `move ID POSITION` / `clear` | **待ち列のみ**削除・並び替え・全消去。ID は `status` の `id`、POSITION は待ち列の先頭を1とする |
| `lock on` / `lock off` | 送信を停止し追加を拒否／再び許可。ロックは再起動後も有効。解除だけでは再生しない |
| `mode stream` / `mode per-track` | キューを保ったまま送出方式を切替（現在曲は先頭から）。`serve --mode per-track` で初期値指定可 |

コマンド成功は**要求の受理**。送出開始・停止完了は `state`, `current`, `pending`, `sender_pid` で確認してください。失敗理由は `recent_failures` に残ります。

## 先読みの切替と診断ログ

先読みあり（既定）は先頭と次の1件、`serve --no-prefetch` は先頭だけを準備します。dry-run / live 共通の起動オプションです。`status` の `prefetch` で確認し、戻すにはオプションなしで起動し直してください。**無効でも `add` は可能**。次曲は `queued` のまま待ち、現曲の終了・スキップ後に取得・正規化するため、stream では曲間の黒画面・無音が長くなり得ます。取得制限、送信解像度、PTS、バッファの設定は変えません。

```sh
# テレビ不要の自動比較（Bash、jq、Go、FFmpeg/ffprobe）。既存デーモンとは別の一時 XDG 環境
scripts/check-prefetch.sh
# 手動で試す場合は「まずドライラン」の端末 A の起動コマンドだけを変更
bin/rollcue serve --dry-run --no-prefetch
```

スクリプトは一時ビルドと同じ合成動画2曲を使い、両条件の `status`、準備順、音声・映像の計測、セッション数を検査します。時系列を端末に表示して一時ファイルを削除します。通常の `serve` は次のファイルに自動で追記します（標準出力のリダイレクト不要）。

```sh
log="${XDG_DATA_HOME:-$HOME/.local/share}/rollcue/diagnostics.jsonl"
tail -n 10 -F "$log"                 # 監視。Ctrl-C で購読のみ終了
# 後で確認：イベントと本編のサンプル。列は時刻、種別、セッション、曲、先読み、経路、
# 結果、映像目標 kbps、映像/音声の遅れ、最大出力間隔、最大書込待ち（時間は ms）
jq -r 'select(.event!="pace" or .track) | [.time,.event,.session,.track,.ahead,.route,
  .result,.target_kbps,.video.lag_ms,.audio.lag_ms,.max_gap_ms,.max_write_ms] | @tsv' "$log"
```

JSON Lines、`time` は送出ホストの RFC 3339 時刻（時差込み）。ファイルは 0600、4 MiB で `.1` に退避し前世代のみ保持します。ローテーションをまたぐ場合は `.1` → 本体の順で読みます。記録が追いつかなければ再生を優先し、`dropped` に欠落件数を表示。書込失敗時は標準エラーに警告して記録を止めます。診断ログにはタイトル、URL、パス、IP、機器 ID、認証情報、子プロセスの生ログやエラー文を保存しません。**通常の `status` や `state.json` はタイトル等を含むため共有しないでください。**

| `event` | 見方 |
|---|---|
| `daemon_start` / `daemon_end` | 起動時に `prefetch` を記録。`dry_run:true` はオフライン。`session` と `track` は起動ごとの通番で、`track` はキューの `id` と同じ |
| `session_start` / `session_end` | 送信器の起動・解放（dry-run は模擬）。`mode` は開始時の方式。テレビ側の接続成功・表示時刻ではない |
| `download_*` / `stage_*` / `normalize_*` | YouTube 取得（再試行込み）／ライブラリからのコピー／検査・正規化。`_start` と `_end` が区間、`ahead:true` は準備開始時に次曲だったもの。`normalize_route` は試した経路 `copy`（無変換検査）・`vaapi`・`cpu`。フォールバック時は複数回出る |
| `track_*` / `fill_*` | 本編／黒無音の送出開始・終了。準備・送出の `result` は `ok` / `error` / `canceled`。次曲への切替で黒無音を止めた場合も `canceled` |
| `bitrate` | Doubletake の `[CAPTURE]` から初期値と変更時の **映像目標** `target_kbps`（変更前 `previous_kbps`）のみ抽出。dry-run や未対応の書式では出ない。値がない状態を 0 kbps と扱わない |
| `pace` | 約1秒ごとと各送出終了時の集計。`window_ms` は区間長、`ts_kbps` は FFmpeg から中継した TS のレート。**どちらの kbps も無線の実測値ではない**。曲番号なしは黒無音。live の per-track は TS 中継がなく対象外 |

`video` / `audio` の `pts_ms` は中継済みの最新 PTS、`lag_ms` は本編・黒無音ごとに各ストリームの最初の PTS を起点とした **単調時計の経過 − PTS の進み**。正なら供給が遅れ気味、負なら先行。最初の PTS までは該当欄なし。フレーム間隔程度の揺れや短い最終区間だけで判断せず、増加が続くかを見ます。`max_gap_ms` は TS 書込完了の最大間隔（起動待ち・進行中の空白を含む）、`max_write_ms` は中継先への最大書込待ち。これらはテレビの再生遅延や音切れ回数ではありません。

### 実機での先読み A/B 比較（本人在宅・Jolly 立ち会い時のみ）

1. `make build` 後、他の送信や旧デーモンと重複させない。比較する現曲・次曲、投入順、次曲を追加する現曲内の秒数を決める。まず同じローカル2曲で、無線の取得競合を調べる場合のみ別の組として許可済みの同じ有限長 YouTube 動画を次曲にする。
2. A は `bin/rollcue serve --live`、B は `bin/rollcue serve --live --no-prefetch`。**同時には起動しない**。それぞれ別端末で `bin/rollcue status` の `dry_run:false`、`mode:stream`、空キュー、`sessions:0`、`prefetch`（A=true / B=false）を確認。予期しない PIN・認証異常なら直ちに `stop` して終了、再ペアリングしない。
3. `bin/rollcue play FILE1` → 決めた秒に `bin/rollcue add FILE2`。同じ区間を自然再生し、「今」と感じたホスト時刻（`date -Ins`）、音のみ／映像のみ／両方、曲頭・曲中・境界を控える。各回 `bin/rollcue stop` → `status` で停止確認 → デーモンを Ctrl-C で終了。ログの `daemon_start` ～ `daemon_end` を条件別に確認する。
4. A で次曲の `ahead:true` が現曲と重なり、B では `track_end` 後に準備が始まることを確認。**同一区間の体感途切れ回数**を第一に、取得中・正規化中・それ以外で目標変更や遅れが重なるか比較する。`fill` の待ち時間と曲境界の乱れは別集計。可能なら順序を逆にして再確認し、目標レート低下だけで原因を断定しない。

## 設定と配置

`configs/config.example.json` を `~/.config/rollcue/config.json` にコピーして **0600** にします（または `serve --config FILE`）。`~` / `$HOME` は展開しません。dry-run は設定なしで開始できます。

| キー | 指定値 |
|---|---|
| `library` | Web から選べる素材だけを置く専用ディレクトリの絶対パス。直下の通常ファイルのみ。空欄は一覧なし |
| `web_origin` | ブラウザから見た完全な origin（末尾 `/` なし）。既定 `http://127.0.0.1:8765`。tailnet は後述の HTTPS origin を指定 |
| `web_login` | Tailscale Serve から受け取るログイン名。設定時は全 Web リクエストで完全一致が必要。CLI には影響しない |
| `doubletake`, `credentials` | **live 専用**。既設 NTP パッチ版実行ファイルと保存済みペアリング JSON の絶対パス |
| `target`, `device_id` | **live 専用**。受信機の IP と保存済みレコードの正確な ID。例の IP は説明用で実機ではない |
| `node` | yt-dlp 用 Node 24 の絶対パス、または `node`（PATH 検索）。live の URL 取得には最近の yt-dlp と対応 JS ランタイム環境が必要 |

実機用の値・ソース URL・ペアリング内容・デーモンの状態ファイルは公開しないでください。ペアリングレコードは該当機器分だけをメモリ上の書込み封印済み FD にして Doubletake に渡し、元ファイルは書き換えません。再ペアリング・探索は行いません。

## スマホ / ブラウザ

デーモンは **TCP を開きません**。CLI の `control.sock` と、権限を狭めた `web.sock` はいずれも 0600。プロキシ先は必ず **web.sock のみ**。GUI はバイナリ同梱、npm・外部フォント・CDN 不要。送出状況、URL/ファイル追加、待ち順・削除、スキップ・停止、ロック、失敗履歴に対応します。

- **ローカルプレビュー**：dry-run を起動し、別の端末で下記を実行。これは手元だけの一時的な転送です（OpenSSH または socat が必要）。ブラウザで `http://127.0.0.1:8765` を開き、終了時は転送を Ctrl-C。SSH クライアントが別ホストならそちらのブラウザを使用します。

  ```sh
  # デーモンのホスト上で。XDG_RUNTIME_DIR 未設定時は /tmp/rollcue-$(id -u)
  socat TCP-LISTEN:8765,bind=127.0.0.1,reuseaddr,fork UNIX-CONNECT:"$XDG_RUNTIME_DIR/rollcue/web.sock"
  # または SSH クライアントで（右端はデーモン側の実パスに置換）
  ssh -N -L 127.0.0.1:8765:/absolute/runtime/rollcue/web.sock YOUR_HOST
  ```

- **スマホは Tailscale Serve**：本人のスマホからだけ到達できる tailnet ACL/grants を設定。`web_origin` を `https://YOUR_HOST.YOUR_TAILNET.ts.net:8444`（実際の小文字名に置換）、`web_login` を本人の Tailscale ログイン名に設定してデーモンを再起動。**他のサービスとポートが重複しないこと**を `tailscale serve status` で確認してから、デーモン側で次を実行してください。Serve が発行する HTTPS URL で操作します。

  ```sh
  tailscale serve --bg --https=8444 "unix:$XDG_RUNTIME_DIR/rollcue/web.sock"
  # このポートだけを閉じる
  tailscale serve --https=8444 off
  ```

Web は Host 完全一致・POST の Origin 完全一致・JSON 必須。CLI の任意パスを Web から指定することはできません。ライブラリ経由の入力はディレクトリ FD 基準で再検査して専用キャッシュへコピーし、そのコピーだけを FFmpeg に渡します。`web_login` は**信頼できる Tailscale Serve がヘッダを付与する前提**です。LAN 直接公開・Funnel・未認証プロキシは対象外です。

## 常駐運用

```sh
install -Dm755 bin/rollcue ~/.local/bin/rollcue
install -Dm644 systemd/rollcue.service ~/.config/systemd/user/rollcue.service
systemctl --user daemon-reload
systemctl --user enable --now rollcue   # 同梱 unit は dry-run
journalctl --user -u rollcue
```

手動の `serve` と同時には起動しません。live 運用に移るときだけ `systemctl --user edit rollcue` で `[Service]`、`ExecStart=`（リセット）、`ExecStart=%h/.local/bin/rollcue serve --live` を改行で指定して再起動。`Restart=on-failure` 後もキューは再開しません。常駐をやめる場合は `systemctl --user disable --now rollcue`。

## 実装の判断と検証状況

1. **制御サーバー・CLI**：単一イベントループで状態と上限30件のキューを所有。準備は最大1ワーカー、先頭＋次の1件まで。操作とワーカー完了を直列化し、古い完了がスキップ後の曲を上書きしない設計。ロックと直近12件の失敗だけを 0600 JSON の atomic rename で保持します。
2. **送出・先読み**：互換 MP4 は検査後無変換、それ以外は 1080p30 H.264（Bフレームなし）＋ステレオ44.1kHz AAC に正規化。映像/音声のみには黒/無音を補完。VA-API が使えなければ libx264、`--software` で固定可。FFmpeg `-re` を各曲ごとに起動し、送信済み PES の最大 PTS（33bit 周回を展開）＋80ms を次の開始時刻とします。188バイト境界の中継と25秒のパイプ書込み期限で詰まりを検出。準備待ち・空キュー中は黒無音を流し、既定8秒で解放（`--idle 0s` で空キュー時の保持なし）。
3. **失敗方針**：yt-dlp は単一動画・Node・`--limit-rate 4M`・H.264/AAC 優先。403 のときだけ別形式で1回再試行。準備失敗は曲単位で除外。送出失敗は同一曲を先頭から間隔を空けて再試行、stream 3失敗で per-track、さらに3失敗で曲を除外。空キューで選択済みの既定モードへ復帰。接続拒否・リセット等を stderr で検出したら再試行せず全停止します。実際のリモコン電源OFFのログパターンは実機で要確認です。
4. **Web と保存領域**：標準ライブラリ中心の JSON 設定、HTTP、埋込み静的 GUI。SSE は状態変更を通知し、経過秒用に毎秒スナップショットを再送。XDG runtime（未指定時 `/tmp/rollcue-UID`）・data・cache の rollcue 専用領域を使用。flock で二重起動を拒否し、終了時にソケットと作業領域を削除、起動時に残存 `run-*` を掃除します。十分な空き容量が必要です。

`make test` は実機不要。キュー先読み・再試行・切断停止・永続ロック、偽 yt-dlp、偽送信器への封印 FD・引数、実 FFmpeg の合成素材と同一 PID 内の連続 TS の PTS、ソケット分離・SSE・Web の入力制限を検査します。FFmpeg/ffprobe がなければメディア統合試験はスキップされます。ローカルブラウザのスマホ表示でもライブラリ追加→送出→ロックまで確認済みです。

回帰試験には、6回の送出失敗後の打ち切りとモード復帰、置換後に完了した準備結果の解放、PTS の周回、音声のみ素材の黒映像補完・互換 MP4 の無変換経路も含みます。長時間ハングした per-track 送信器は素材尺＋90秒で打ち切ります。

### その他の実機チェック（本人立ち会い限定）

1. テレビを使える時間帯に他の送信を終了。短いローカル素材2本を用意してまず dry-run で試す。必要なら資格情報ファイルのチェックサムを手元だけで控える。unit と手動デーモンを重複させない。
2. dry-run を終了し、非公開設定を確認して `rollcue serve --live`。別端末の `rollcue status` で `dry_run:false`・空キュー・`sessions:0` を確認。ここでは画面変化がないこと。ロック中なら意図して `lock off`。
3. `play FILE1` → `add FILE2`。まず自然切替で映像・音声・同期・曲末の欠け・通常放送へ戻らないことを確認。再度2件投入して次曲 `ready` で `skip`。同一 PID / sessions だけでは合格としない。
4. 空キュー8秒以内の追加で再利用、追加しない場合と `stop` では PID が消え TV の占有が解けること。`lock on` では追加が拒否されること。`mode per-track` でも1曲確認後 `mode stream` に戻す。
5. 予期しない PIN 表示・認証異常なら **直ちに `stop` → デーモン終了**。再ペアリングせず、個人情報を伏せて原因確認。電源OFFの確認は合意がある時のみ、`watch` で停止を観察し再接続の兆候があれば即 `stop`。
6. ローカル成功後のみ再生を許可された有限長 YouTube 動画で先読み・帯域・失敗表示を確認。最後は `stop` → `status` → デーモン終了。資格情報のチェックサム不変を手元で照合し、不要な Serve 公開も閉じる。
