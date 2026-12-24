# rollcue

REGZA 43M550M 向けの AirPlay 送出キュー。プロトコル処理は NTP 対応 Doubletake に任せ、Go バイナリひとつで常駐制御と操作を担当します。

## 最小構成（オフライン）

Linux / Go 1.26.8+、FFmpeg / ffprobe が必要です。

```sh
make build && make test
bin/rollcue serve --dry-run          # 端末 A（既定も offline）
# 端末 B
bin/rollcue play ./first.mp4
bin/rollcue add ./second.mp4
bin/rollcue status
bin/rollcue skip
bin/rollcue stop
```

`add` は空なら開始、`play` は置換。操作成功は受理を示し、準備・停止完了は status で確認します。`help` で全操作を表示。上限は現曲込み30件、先読みは次の1件まで。単一イベントループがキューを所有し、時間のかかる準備・送出は取り消せる別ワーカーで行います。起動時は常に空キューで、受信機の探索や自動再開はしません。送信ロックと直近の失敗12件だけを非公開の XDG データディレクトリに atomic rename で保存。CLI は所有者専用の Unix socket を使用し、デーモンを自動起動しません。

進捗：制御サーバー・CLI・連続TS送出・YouTube準備・常駐設定を実装。実送信は未検証、スマホ操作は次段階。

## 送出と準備

- 既定の `stream` では FFmpeg 8+ の `-re` ペーサを曲ごとに切り替え、同じ Doubletake の stdin に188バイト境界で送出。実送出した最大 PTS + 80ms を次の曲のオフセットに使用。準備待ち・空キュー（既定8秒、`--idle 0s` で無効）には黒画面と無音を流します。`sender_pid` と `sessions` は接続成功ではなくプロセスの指標です。`elapsed_s` はペーサ起動からの概算です。
- H.264 1080p30 / AAC 44.1kHz ステレオに揃えます。互換 MP4 はデコード確認後にコピー送出。それ以外は VA-API → libx264（`--software` で固定）、映像や音声がない場合は合成します。FD・プロセスグループごとキャンセルし、作業領域は終了時と次回起動時に掃除します。
- 単一 YouTube 動画 URL のみ受理（他ホスト・ライブ・リスト展開なし）。**live 時だけ** yt-dlp に Node / `--limit-rate 4M` / H.264+AAC 優先形式を指定。403 の場合だけ別形式で1回再試行。失敗曲は除外して次へ進みます。
- 送信失敗は同一曲を先頭から間隔を空けて再試行。stream 3失敗で `per-track`、さらに3失敗で曲を除外。空キューで既定モードへ戻ります。`mode per-track` で手動切替も可。接続拒否・リセット・認証失敗等の stderr を検出したら再試行せず全停止（実機ログパターンは未確認）。
- `--dry-run` はローカルの同じ正規化・TS 経路を破棄先へ流し、資格情報・Doubletake・URL ダウンロードを使いません。オフライン試験は `go test -race ./...`（FFmpeg があれば合成素材の実パイプとPTSも検査）。

### 実機向け設定と常駐（立ち会いまでは起動不要）

`configs/config.example.json` を `$XDG_CONFIG_HOME/rollcue/config.json`（既定 `~/.config/rollcue/config.json`）へコピーし、chmod 600。Go 標準ライブラリで厳密に読める JSON を採用。パスは絶対パスで、`~` や `$HOME` は展開しません。`target`・`device_id` は本人の保存済みペアリングに合わせ、`doubletake` は既設の **NTP パッチ版**、`credentials` は既存ストアを指定。元ファイルには書き込まず、該当レコードのみ封印済み memfd で子へ渡します。新規ペアリングはしません。設定・状態・キャッシュはコミットしないでください。

常駐はビルド後 `install -Dm755 bin/rollcue ~/.local/bin/rollcue`、`install -Dm644 systemd/rollcue.service ~/.config/systemd/user/rollcue.service`、`systemctl --user daemon-reload` → `systemctl --user enable --now rollcue`。同梱 unit は常に dry-run。live 運用に移るときだけ `systemctl --user edit rollcue` で `[Service]` の `ExecStart=` を空行でリセットし、次の行に `ExecStart=%h/.local/bin/rollcue serve --live` を指定して再起動。`Restart=on-failure` 後も再生は再開しません。
