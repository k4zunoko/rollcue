# rollcue

REGZA 43M550M 向けの AirPlay 映像送出キュー。YouTube の単一動画またはローカル素材を CLI・スマホから追加し、デーモンが次の1件を先読みします。通常の曲送りとスキップでは **Doubletake の送信セッションを維持**します。

**検証範囲：ローカルのみ。** Go サーバー・CLI・組み込み Web GUI は実装済みです。実機での認証・映像・音声・切替時間と、外部 YouTube の取得は未確認です。起動時は空キュー。明示的な `--live` と素材投入の両方がなければ受信機には接続しません。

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

### 後日の実機チェック（本人立ち会い限定・未実施）

1. テレビを使える時間帯に他の送信を終了。短いローカル素材2本を用意してまず dry-run で試す。必要なら資格情報ファイルのチェックサムを手元だけで控える。unit と手動デーモンを重複させない。
2. dry-run を終了し、非公開設定を確認して `rollcue serve --live`。別端末の `rollcue status` で `dry_run:false`・空キュー・`sessions:0` を確認。ここでは画面変化がないこと。ロック中なら意図して `lock off`。
3. `play FILE1` → `add FILE2`。まず自然切替で映像・音声・同期・曲末の欠け・通常放送へ戻らないことを確認。再度2件投入して次曲 `ready` で `skip`。同一 PID / sessions だけでは合格としない。
4. 空キュー8秒以内の追加で再利用、追加しない場合と `stop` では PID が消え TV の占有が解けること。`lock on` では追加が拒否されること。`mode per-track` でも1曲確認後 `mode stream` に戻す。
5. 予期しない PIN 表示・認証異常なら **直ちに `stop` → デーモン終了**。再ペアリングせず、個人情報を伏せて原因確認。電源OFFの確認は合意がある時のみ、`watch` で停止を観察し再接続の兆候があれば即 `stop`。
6. ローカル成功後のみ再生を許可された有限長 YouTube 動画で先読み・帯域・失敗表示を確認。最後は `stop` → `status` → デーモン終了。資格情報のチェックサム不変を手元で照合し、不要な Serve 公開も閉じる。
