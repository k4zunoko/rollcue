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

進捗：制御サーバー・CLI・ローカルドライラン実装済み。連続ストリーム送出とスマホ操作は次段階。
