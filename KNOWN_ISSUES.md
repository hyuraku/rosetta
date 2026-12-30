# Known Issues — 既知の安全性問題

> 最終検証: 2026-09-07 against commit `61daab8`
>
> This file is the **live, authoritative status** of the safety issues found in the
> 2026-07-07 safety review. The frozen report with full evidence and reproduction
> scenarios is [docs/safety-review-2026-07-07.md](docs/safety-review-2026-07-07.md).
> Update this file (not the report) whenever an issue's status changes.
>
> A second, independent re-audit on 2026-09-06 (against the same commit `d370c72`)
> found 16 additional problems, tracked below as Group R. Its frozen report is
> [docs/raft-audit-2026-09-06.md](docs/raft-audit-2026-09-06.md) — do not edit it;
> record status changes for Group R here, the same as for A–E.

このファイルは [docs/safety-review-2026-07-07.md](docs/safety-review-2026-07-07.md)
（2026-07-07 時点の安全性レビュー報告書・凍結）および
[docs/raft-audit-2026-09-06.md](docs/raft-audit-2026-09-06.md)
（2026-09-06 時点の再監査報告書・凍結）で確認された問題の**現在のステータス表**です。
修正が main にマージされたら、該当行の状態と修正 commit をこのファイルで更新してください。
両報告書そのものは編集しないこと。

## サマリ

| 状態 | 件数 |
|---|---|
| ✅ FIXED | 49（A1–A8, B1, B2, B3, C1, C2, C3, C4, D1, D2, D3, D4, D5, E1, E2, R1, R2, R3, R4, R5, R6, R9, R10, R11, R12, R13, R14, R15, R16, R17, R18, R19, R20, R21, R22, R23, R24, R25, R26, R27, R28, R29） |
| 🟠 PARTIAL | 0 |
| ❌ UNFIXED | 0 |

**実用上の含意**: ログ圧縮（グループ A）の受信側 §7 保持ルール（A7）は解消済みで、圧縮を
有効にしても分岐 suffix を無条件保持することはない。2026-09-06 の再監査で見つかった snapshot
経路の 3 件（R3: Raft state と KV snapshot の世代整合、R4: メタデータとペイロードの同一世代化、
R5: 古い snapshot による後退の禁止）も解消した（`0695b95` / `f53617e` / `156510a`）。
InstallSnapshot 受信は「KV payload を durable 化 → Raft 境界を durable 化 → メモリ適用」の
順序不変条件を守り、crash 時は必ず復旧可能な側（snapshot が Raft より新しい）に倒れる。
同じ受信経路に残っていた B3（`rs.mu` 保持のまま `applyCh` へブロッキング送信）の **liveness**
リスクも解消した（`f873d9b`）: 適用は専用の applier goroutine に分離され、コミット経路と
InstallSnapshot 受信は「適用可能になった」ことを通知するだけになったため、遅い state machine や
遅い storage が RPC と選挙タイマーを止めることはなくなった。順序不変条件（payload → 境界 →
メモリ）は受信ハンドラ内でそのまま保たれ、非同期になったのは 3 番目の引き渡しだけである。

停止処理も同時に整理した（R19・`7c96f14` / `13570d5`）。`RaftNode.Kill` は自分が起動した
goroutine（event loop・applier・replication・投票・ReadIndex heartbeat・圧縮）の終了を待って
から返るようになり、`main.go` は「HTTP API → Raft transport → `raftNode.Kill()` → `kvs.Close()`」
の順で停止する。applyCh の送信者は applier ただ 1 本で、Kill が返った時点で終了しているため、
その後の `Close()` で `send on closed channel` に落ちることはない。

読み取りは ReadIndex 化により線形化されている（D1–D3 解消。選挙直後は当選時 no-op が
コミットされるまで一時的に読みが待たされる）。Log Matching（R1: `Start` の leader 確認と
append の原子化）と AppendEntries の duplicate ACK（R2: 未永続 merge のロールバック）は解消した
（`2c26b9a` / `c362ae4`）。R3–R5 の解消により、監査が指摘した snapshot 経路の State Machine
Safety 違反経路は塞がった。R9–R12（KV/client/API の細部）と、AppendEntries の境界 term 照合・
commit 上限（R13）、InstallSnapshot の chunk 転送（R15）も解消した。R14（joint consensus による
動的メンバーシップ）も解消した（`9da332c` / `3a82a6a` / `49e513e` / `54fba63`）: クラスタ構成は
ログエントリで決まり、受け取った時点で有効になり、joint 中の合意は旧・新それぞれの過半数を要する。
R16（`config.Config` の `ElectionTimeout`/`HeartbeatTimeout` を raft に配線、`5aff2e6`）と
R18（benchmark/examples の契約、`3438f81`）も解消した。最後に残っていた R20（learner／
non-voting member の追いつき段階、`37a60f5` / `40f92cf`）も解消し、`POST /cluster/add` は
サーバーを quorum に数えない learner として追加するようになった。leader は learner が
追いついた時点で自動的に C_old,new へ昇格させる。これで監査由来の ID（R1–R20）はすべて閉じた。
一方、R20 の実装と審査の過程（2026-09-07）で見つかったフォローアップを R21–R26 として起票した:
テストヘルパーの停止順（R21）、learner 昇格の書き込み負荷下での飢え（R22）、snapshot 経路の
commit 遅延（R23）・heartbeat 停止（R24）・受信バッファ無制限（R25）、persist 失敗応答による
全ログ再送（R26）。いずれも P3 で、安全性性質の違反ではなく liveness／資源／テストの項目である。
R21–R26 はすべて修正済みである。その修正中（2026-12-28）に、follower に入っていない snapshot を leader が
「入った」とみなす問題（R28・`3390782`）を、その修正中（2026-12-30）に、逆に入った snapshot を認識できず
送り続ける問題（R29・`318a3e8`）を見つけ、どちらも修正した。
ID が閉じたことは「監査されていない経路が無い」ことの証明ではない。
本プロジェクトは学習用であり、本番運用可ではない。

降格処理は `becomeFollowerLocked` に一本化され（R6・`ac93fcb`）、高 term を見て降格した元 leader も
選挙タイマーが再始動して自力で立候補できる。既知の data race 2 件も解消した（E1・`c5fdc0f`、
E2・`7e3eb61`）。あわせて replication は peer ごとに直列化され、`MatchIndex`/`NextIndex` は
成功応答で後退しなくなった（`499c4b8`）— 同一 follower に AppendEntries と 5 秒の
InstallSnapshot が並走し、応答が逆順に戻ると follower の進捗が巻き戻る問題への対処。

クライアントのリトライは D4/D5 の配線により重複検出の機構自体は実 API 経路に乗ったが、
**ClientID を指定した場合に限る条件付きの at-most-once** であり（`kvstore/store.go:386`）、
「無条件に at-most-once 化済み」ではない。committed 済みの結果解決（opID を `pendingOps` で
引く経路）と `Client` 側の並行書き込み・失敗時契約は R9/R10 として解消済み（`29bf047` /
`73e744f`）: `pendingOps` への登録は `raft.Start` の**前**に行われ、失敗時は登録を削除する
ようになった（早い apply による結果の握りつぶしがなくなった）。`Client.Put`/`Delete` は
seqNum 採番から `sendRequest` 完了まで同一 mutex を保持し、Client ごとに書き込みを直列化する
ようになった。`sendRequest` が全サーバーに失敗したときは `ErrResultUnknown` をラップして返し、
「操作の成否が不明である」ことを呼び出し元に伝える。

なお、これまで暫定策として案内していた `MaxRaftState=0`（圧縮無効）は**設定として指定できない**
（`config/config.go:123-125` の `Validate` が正数を強制する）。A7 修正前の暫定策の記述は
この点で実態と食い違っていた。

## グループ A: ログ圧縮のインデックス体系（すべて通常運転で発火しうる）

| ID | 概要 | 状態 | 根拠（現コード）/ 修正 commit |
|---|---|---|---|
| A1 | AppendEntries 受信側が LastIncludedIndex オフセット未対応 → 圧縮済みフォロワーのログ恒久破壊 | ✅ FIXED | `8ad5367`（絶対index一貫性チェック＋境界を越えない衝突探索） |
| A2 | 投票経路が snapshot を無視し「空ログ」を名乗る → Leader Completeness 違反 | ✅ FIXED | `8ad5367`（RequestVote/startElection を絶対 index で評価、§5.4.1） |
| A3 | 圧縮済みノード当選時に NextIndex が相対/絶対混同 → クラスタ書き込み不能 | ✅ FIXED | `8ad5367`（initializeLeaderState が NextIndex を絶対 index で seed） |
| A4 | updateCommitIndex が相対長と絶対 CommitIndex を比較 → リーダー圧縮後コミット恒久停止 | ✅ FIXED | `8ad5367`（絶対 last index でコミットを前進） |
| A5 | 再起動時に LastApplied がスナップショットから復元されない → 二重適用・範囲外 panic | ✅ FIXED | `8ad5367`（loadPersistentState で CommitIndex/LastApplied を復元＋範囲外ガード） |
| A6 | production で Snapshotter 未配線（3 層のギャップ）→ InstallSnapshot が発火しない/必ず失敗 | ✅ FIXED | `d0cbdc1`（RaftSnapshotter を SetSnapshotter で本番配線＋型アサーションでインターフェース互換を担保）＋ `c516f54`（parseSnapshotBytes で V2 形式をパースし 3 ギャップをすべて解消） |
| A7 | InstallSnapshot 受信側が分岐 suffix を term 検査なしで保持 → Log Matching 違反 | ✅ FIXED | `019d33e`（`logAfterSnapshot` が論文 §7 Figure 13 の受信ルール 6/7 を実装。`LastIncludedIndex` の index/term が一致するときだけ以降を保持し、不一致・照合対象なしなら全破棄） |
| A8 | フォロワー側スナップショットが永続化されない → クラッシュで恒久復元不能 | ✅ FIXED | `c516f54`（installSnapshotFromApplyMsg が saveSnapshot でフォロワー側スナップショットを永続化） |

## グループ B: コミット済みエントリの喪失

| ID | 概要 | 状態 | 根拠（現コード）/ 修正 commit |
|---|---|---|---|
| B1 | applyCh 満杯時にコミット済みコマンドを黙って破棄 | ✅ FIXED | `9a90cf5`（ブロッキング送信化。ただしトレードオフあり — 下記「注記 1」） |
| B2 | AppendEntries の無条件切り詰めでコミット済み suffix が消える（論文 §5.3 step 3 違反） | ✅ FIXED | `7151e77`（論文 §5.3 step 3 準拠の conflict ベース切り詰め） |
| B3 | InstallSnapshot（および全コミット経路）が rs.mu 保持のまま applyCh へブロッキング送信（PLAUSIBLE）。R3 の修正で、同じ臨界区間に snapshot payload の同期書き込みも加わった | ✅ FIXED | `f873d9b`（専用 applier goroutine に分離: `raft/applier.go`。`UpdateCommitIndex`／`AppendEntries`／leader の `updateCommitIndex`／`InstallSnapshot` は `rs.mu` 下で `notifyApplierLocked` を呼ぶだけになり、applier が `takeApplyWork` でバッチを**コピー**してからロック外で送信する。`LastApplied` はバッチ確保時にロック内で進める — R5 の単調性ガードが同じロックで `LastApplied` を見るため、snapshot は「applier がこれから渡す全 command より厳密に新しい」ときだけ受理され、これが 2 系統の順序を決める。snapshot index N より上の command は必ず snapshot の後に届く。N 以下の command は先行バッチの残りとして後に届きうるが、KV 側の単調性ガードが捨てる。InstallSnapshot の順序不変条件（payload durable → 境界 durable → メモリ適用）はハンドラ内でそのまま。回帰テスト `raft/applier_internal_test.go`） |

## グループ C: 永続化規律

| ID | 概要 | 状態 | 根拠（現コード）/ 修正 commit |
|---|---|---|---|
| C1 | RequestVote が term/votedFor を persist しない → 同一 term に 2 リーダー | ✅ FIXED | `2a35ce9`（PR #11、応答前 persist + 失敗時 VoteGranted=false） |
| C2 | ハートビート経由の term 更新が persist されない | ✅ FIXED | `2a35ce9`（降格パス 3 箇所も対応） |
| C3 | persist() のエラー無視 | ✅ FIXED | RPC 応答経路は `2a35ce9`。リーダー自身の追記経路は `ffc2926`（`AppendLogEntry` は `(int, error)`、`TruncateLogAfter` は `error` を返し、persist 失敗時はメモリ上の変更をロールバック。`Start()` もエラーを返し、KV 層は即座に操作を失敗させる。当選時 no-op も同様にロールバック） |
| C4 | 永続状態ロード失敗で「記憶喪失ノード」として参加 | ✅ FIXED | `2a35ce9`（ロード失敗時は起動拒否 `main.go:294-297`） |

## グループ D: 読み取り・クライアント処理の linearizability

| ID | 概要 | 状態 | 根拠（現コード）/ 修正 commit |
|---|---|---|---|
| D1 | リース期間にランダム electionTimeout を流用 → stale read | ✅ FIXED | `b3b21a4`（リース機構を撤去。CanServeReadOnlyQuery/lastLeaderConfirmation を削除し ReadIndex に置換） |
| D2 | リース起点が応答受信時刻（送信時刻でなく）→ 違反窓が拡大 | ✅ FIXED | `b3b21a4`（リース撤去によりリース起点そのものが消滅） |
| D3 | 当選時 no-op エントリなし（論文 §8 違反、最も再現容易な stale read） | ✅ FIXED | `60fd631`（becomeLeader が current-term no-op を追加＋ ReadIndex で過半数確認・適用待ち: raft/noop.go, raft/readindex.go） |
| D4 | 重複検出（ClientID/SeqNum）が実 API 経路から未配線 → リトライで二重適用 | ✅ FIXED | `52afd48`（ClientID/SeqNum を PUT/DELETE 経路に配線し at-most-once 化） |
| D5 | 適用成功後に spurious な "leadership lost" エラー → 不要リトライを誘発 | ✅ FIXED | `16a9b31`（コミット済みは log index で解決し、ロール変化後も結果を返却） |

## グループ E: data race

| ID | 概要 | 状態 | 根拠（現コード）/ 修正 commit |
|---|---|---|---|
| E1 | startElection がロック外で ResetElectionTimer を呼ぶ | ✅ FIXED | `c5fdc0f`（`resetElectionTimerLocked` を新設し `rs.mu` 保持下の内部経路をすべてそれに統一。公開 `ResetElectionTimer` は自分でロックを取るので外部呼び出し元は不変。`startElection` は term を刻むのと同じ臨界区間で再始動する。`RaftNode.GetLeader` が `rs.mu` なしで読んでいた `currentLeader` も `GetCurrentLeader()` 経由に変更。回帰テスト `raft/timerrace_internal_test.go`） |
| E2 | 送信エントリの backing array を ロック外 marshal 中にハンドラが書き換えうる | ✅ FIXED | `7e3eb61`（`replicateToPeer` がロック内で entries を新しいスライスへコピーしてから transport に渡す。`LogEntry.Command` は受信側が読むだけなので浅いコピーで足りる。1 回の送信量の上限（maxEntriesPerAppend）は未導入で範囲外。回帰テスト `raft/sendentries_internal_test.go`） |

## グループ R: 2026-09-06 再監査で確認された問題

[docs/raft-audit-2026-09-06.md](docs/raft-audit-2026-09-06.md)（凍結・対象 commit `d370c72`）
で新規に確認された問題（R1–R18）と、その修正作業中に見つかった問題（R19 以降。監査には存在しない）。
R1–R18 はいずれも `go test ./...`／`go test -race ./...` が green のままで検出されない静的確認
として起票された。R1–R5・R14・R15・R17・R19・R20 には障害注入・世代競合・停止順・構成変更の
決定的テストが付いている。R19 は例外的に `-race` でも捕まる panic だったが、
発火が停止時のタイミング依存だったため CI では不安定失敗としてしか現れていなかった。
R7・R8 は監査に存在しない（欠番ではなく、そもそも採番されていない）。
R21–R26 は 2026-09-07 の R20 実装・審査（PR #33）で見つかったフォローアップで、いずれも P3。
すべて修正済み。R21 の不安定失敗を除き、既存の `go test`／`-race` では検出されていなかった。
R27 は 2026-12-24 に決定論的シミュレーション（`sim/`）で見つかった項目（P3）で、修正済み。
R28 は 2026-12-28 に R22・R23 の修正中に、R29 は 2026-12-30 に R28 の修正中に見つかった項目で、
どちらも修正済み。

| ID | 概要 | 優先度 | 状態 | 根拠（現コード）/ 監査参照 |
|---|---|---|---|---|
| R1 | `RaftNode.Start` が leader/term 確認と `AppendLogEntry` の durable append を別の `rs.mu` 臨界区間で行うため、その間に降格・高 term 化を挟むと非 leader が command を書き込みうる（Log Matching 違反） | P0 | ✅ FIXED | `2c26b9a`（`RaftState.Start` が role 確認・term stamp・persist・ロールバックを `rs.mu` 1 回の中で行う。追記本体は `appendEntryLocked` に切り出し `appendNoOpLocked` と共有。`RaftNode.Start` は委譲のみで返り値の契約は不変） |
| R2 | AppendEntries が保存失敗後の同一要求の再送を `Success=true` で ACK しうる。`mergeLogEntries` は初回適用時に persist が失敗してもメモリ上の追記をロールバックしないため、再送時は「既に一致」と判定されて persist をスキップし、未永続のまま成功応答が返る。C3 の範囲不足であり、KNOWN 注記 2 の「安全側」評価は誤り | P0 | ✅ FIXED | `c362ae4`（persist 失敗時に merge 前のログへロールバック。`mergeLogEntries` は衝突位置で `Log[:pos:pos]` と cap を切って追記するため上書きが起きず、保存しておいた slice header が有効な復元先になる。dirty フラグ方式ではなく「呼び出し完了後はメモリとディスクが一致する」という単一不変条件を選択） |
| R3 | Raft state の境界 persist（InstallSnapshot 受信）と KV snapshot の保存が別段階で行われ、2 ファイル間の世代整合性（atomicity）がない。片方だけ保存できた状態で crash すると復旧不能または不整合になる | P0 | ✅ FIXED | `0695b95`（受信経路に「KV payload durable → Raft 境界 durable → メモリ適用」の順序不変条件を導入し、handler の doc comment に明記。`raft/rpc.go:678-789`。crash は必ず「snapshot が Raft より新しい」復旧可能な側に倒れる。`ApplyMsg.SnapshotPersisted` で KV 側の二重書きを抑止。起動時は `persistence.VerifySnapshotConsistency`（`persistence/consistency.go:52`）を `main.go:240` の `verifyDurableState` から呼び、Raft 境界が snapshot より進んでいれば起動拒否（C4 と同じ fail-closed）、逆向きは applyLoop の単調性ガード（`kvstore/store.go:265-268`）が吸収。`InstallSnapshot`/`TruncateLogTo` は persist 失敗時にメモリをロールバック） |
| R4 | leader 送信側で snapshot のメタデータ（`LastIncludedIndex`/`LastIncludedTerm`）と実データ（`ReadSnapshot()` の戻り値）を別々のタイミングで読むため、両者が別世代になりうる | P0 | ✅ FIXED | `f53617e`（`Snapshotter.ReadSnapshot` が `*SnapshotData`（index/term/data）の immutable envelope を返すよう変更。`sendSnapshotToPeer`（`raft/rpc.go:533-590`）は `InstallSnapshotArgs` と follower の MatchIndex/NextIndex をその envelope だけから組み立てる。ロック内で読んだ nextIndex は「その envelope が follower を前進させられるか」の判定にのみ使う） |
| R5 | 受信側は snapshot の新旧を Raft の `LastIncludedIndex` としか比較せず（`volatile.CommitIndex`/`LastApplied` とは無関係）、KV 側 `installSnapshotFromApplyMsg` は適用済みインデックスとの比較なしに無条件で state を置換する。遅延・重複配送された古い snapshot が KV 状態を後退させうる | P0 | ✅ FIXED | `156510a`（Raft 側は `args.LastIncludedIndex <= volatile.LastApplied` なら term 更新と timer reset だけ行って無視する: `raft/rpc.go:716-722`。`InstallSnapshotFromData` にも同じ規則。KV 側 `installSnapshotFromApplyMsg` は `msg.SnapshotIndex <= lastAppliedIndex` を無視する単調性ガードを持つ: `kvstore/store.go:355-362`） |
| R6 | 降格経路（高 term を見た `requestVoteFromPeer`/`replicateToPeer`/`sendSnapshotToPeer`）が `ResetElectionTimer` を呼ばないため、`becomeLeader` で停止した選挙タイマー（`raft/noop.go:35`）が再始動せず、降格後にそのノードが二度と選挙に参加しなくなりうる。E1（ロック外 `ResetElectionTimer`）と隣接する経路だが別の欠陥 | P1 | ✅ FIXED | `ac93fcb`（`becomeFollowerLocked`（`raft/state.go`）を唯一の follower 遷移として新設。state=Follower・term 更新と VotedFor=nil・`currentLeader`・`rs.leader = nil`・選挙タイマー再始動・persist を 1 箇所にまとめ、降格 3 経路と `stepDown`（`raft/readindex.go`）、受信 3 経路（RequestVote/AppendEntries/InstallSnapshot）、`startElection` の persist 失敗経路をすべてこれに統一。persist は term が動いたときだけ行うので heartbeat 経路は従来どおりディスク I/O なし。persist 失敗時の方針は各経路の従来どおり（RPC 応答経路は拒否応答、送信側は log のみ）。`rs.leader = nil` により「`rs.leader != nil` ⇔ leader」が成り立つので `replicateToPeer` は読み出し前に role を再確認する。回帰テスト `raft/followertransition_internal_test.go`） |
| R9 | `kvstore/store.go:598` で `raft.Start` を呼んだ後、`:611-614` で `pendingOps` に登録するため、その間に committed → applied が完了すると `applyLoop`（`:290-298`）が該当 `opID` を見つけられず結果を握りつぶし、クライアントは実際には成功した操作を timeout として扱う | P1 | ✅ FIXED | `29bf047`（`executeOperationWithResult` が `pendingOps[opID]` の登録を `raft.Start` 呼び出しの**前**に行うよう変更。`Start` が `!isLeader` または `err != nil` を返したら登録を削除し、失敗した Start がエントリを永遠に leak させないようにした。実際の競合窓（`Start` 返却から次の行までの数ナノ秒 vs 単一ノードの commit を駆動する 50ms のハートビート tick）を black box で再現するテストは raft/ 側の変更が必要で本 PR の範囲外のため、`kvstore/store_pendingops_order_test.go` は実コンポーネント（実 `raft.Start`・実 `applyLoop`）を使い登録を意図的に遅らせて同じ不変条件を直接実証するテストと、Start 失敗時の leak 防止を検証する回帰テストの 2 本で担保） |
| R10 | `kvstore/client.go` の `Put`/`Delete` は `seqNum` を採番した後に送信 mutex を解放するため（`:80-91`）、並行呼び出しの到着順を保証しない。`sendRequest`（`:120-184`）は timeout やネットワークエラー時に操作が実際に適用されたかどうかを呼び出し元に伝えない | P1 | ✅ FIXED | `73e744f`（承認済み方針「client ごと同時 1 要求」を採用。`Put`/`Delete` は `seqNum` 採番から `sendRequest` 完了まで `c.mu` を保持し、同一 `Client` からの書き込みを直列化する — 並行して書きたい呼び出し元は `Client` を分ける。`Get` は seqNum を持たないため直列化されない。全サーバー失敗時は新設の exported `ErrResultUnknown` をラップして返し、「操作が適用済みか不明」であることと、同じ `Client` で `Put` を再度呼ぶと新しい seqNum になり dedup されない（内部リトライは同一 seqNum なので at-most-once が効く）ことを doc comment に明記） |
| R11 | `Client.Batch`（`kvstore/client.go:216-240`）が `POST /kv/batch` を送るが、`main.go` にそのルートはなく `/kv/` prefix ハンドラ（`handleKV` → `handlePut`）に落ちる。`BatchArgs{Operations}` は `PutArgs{Key,Value}` として空文字列にデコードされ、空 PUT が `success:true` で返る — batch は実装されていないのに黙って（誤った）成功を返す | P1 | ✅ FIXED | `e71926a`（サーバー側 `handleKV` が path `/kv/batch` をどのメソッドでも `501 Not Implemented`（JSON `{"success":false,"error":"batch operations are not implemented"}`）で拒否するようになり、`handlePut` は空 key を `400` で拒否するようになった。クライアント側 `Client.Batch`/`PutBatch`/`GetBatch` は HTTP リクエストを送らず exported `ErrBatchNotImplemented` を返す。`BatchOperation`/`BatchArgs`/`BatchReply` は TODO.md「Advanced Query Features」向けの予約された wire shape として維持） |
| R12 | `-join` 失敗はログ出力のみで起動は継続する（fail-open）。`ClusterManager` のノード一覧は HTTP レベルの参加/離脱を記録するだけで Raft quorum には反映されない。`StartDiscovery`（`network/discovery.go:99`）は通常起動経路から呼ばれない | P1 | ✅ FIXED | `9d411ba`（動的メンバーシップ（R14）が実装されるまでの暫定として、`validateJoinFlag` を新設し `-join` に非空値が渡されたら起動を拒否する fail-closed に変更。フラグ自体は予約として残し、`clusterManager.JoinCluster` の呼び出しは削除。`config.Validate` に (i) `Peers` に自ノードの `NodeID` を含めない、(ii) `Peers` 内でアドレスが重複しない、(iii) `Peers` のアドレスが自ノードの `ListenAddr` と重複しない、の 3 検査を追加し、`-join` を使わない固定 `-peers` 運用の設定不整合を起動時に検出できるようにした）。**現状（R14 実装後）**: 管理 API（`POST /cluster/add`）が入ったが `-join` は**引き続き拒否**する。参加は leader への申請で行うものであり、参加する側が自分で名乗る `-join` では「クラスタが合意したか」を知る手段がないため。`network/discovery.go` の `ClusterManager`／`/cluster/join|leave|nodes` も R14 の経路には入っておらず、依然として Raft quorum には反映されない（HTTP レベルの記録のみ）。`config.Validate` の 3 検査も起動時の `-peers` 検査としてそのまま有効。新ノードの起動手順は `docs/api.md` を参照 |
| R13 | AppendEntries の境界 term 検査・commit 上限が §5.3 の規律を完全にはカバーしない: `PrevLogIndex` が snapshot 境界と一致・それ以下のケースでは term を検証せずに素通りする分岐がある（`:153-163`）。commit index は `min(args.LeaderCommit, rs.lastAbsLogIndex())` で前進するのみで、当該リクエストで実際にマージされた末尾との整合は別途確認されない（`:191-194`） | P1 | ✅ FIXED | R13-1（`f0b0ba9`）: `checkLogConsistency` に切り出し、`PrevLogIndex == LastIncludedIndex` で `PrevLogTerm` を `LastIncludedTerm` と照合、`PrevLogIndex < LastIncludedIndex` でも `Entries` が境界エントリ自体を含む場合は同様に照合。不一致は `ConflictTerm=-1, ConflictIndex=LastIncludedIndex+1` で拒否し続ける（committed prefix 不一致は snapshot 再送でも解決しないため、安全側で拒否し続ける設計。理由は `raft/rpc.go` の `checkLogConsistency` コメントに明記）。R13-2（`4d81414`）: commit index を `min(LeaderCommit, PrevLogIndex+len(Entries), lastAbsLogIndex())` に変更し、Figure 2 receiver rule 5 の「当該リクエストの末尾」を超えて前進しないようにした。R13-3（`ae33b52`、PR #26 のフォローアップ）: `replicateToPeer` が `NextIndex` を読む前に `clampNextIndexIfStale` で `lastAbsLogIndex()+1` にクランプし、`TruncateLogAfter` 後の stale な `NextIndex` による panic を解消。R13-4（`87234ad`、PR #24 のフォローアップ）: merge 後の persist 失敗応答に `ConflictTerm=-1, ConflictIndex=PrevLogIndex+1` を設定し、leader が `NextIndex` を 1 に戻して全ログを再送する退行を防止。変更箇所は `raft/rpc.go`（`checkLogConsistency`、`AppendEntries` の commit index 計算、`clampNextIndexIfStale`、`replicateToPeer`）。回帰テスト `tests/unit/appendentries_bounds_test.go`、`raft/appendentries_bounds_internal_test.go` |
| R14 | Joint consensus・構成変更ログエントリ・新旧 quorum の二重確認は未実装。`network/discovery.go` の `ClusterManager` は HTTP レベルの参加/離脱のみで Raft レイヤーの安全なメンバーシップ変更ではない | P2 | ✅ FIXED | 監査 §6 の推奨順（state → quorum → 管理 API → snapshot）で 4 commit。**state**（`9da332c`）: `ClusterConfig`（`raft/membership.go`。`Voters`／joint 中のみ非 nil の `OldVoters`、いずれも nodeID→addr）を新設し、構成は `LogEntry.Type == "config"` のエントリ（Command は構成の JSON 文字列）としてログに乗る。`PersistentState.Config`（現在有効な構成）と `PersistentState.SnapshotConfig`（`LastIncludedIndex` 時点の構成）を `raft_state.json` に追加。論文 §6 のとおり **commit ではなく追記時点**で有効になり、切り詰めで構成エントリが消えれば直前の構成へ戻る — 両方とも「ログから再導出する」（`recomputeConfigLocked`）1 つの規則から出る。再導出は `mergeLogEntries` 後・`TruncateLogAfter`・`TruncateLogTo`・`TakeSnapshot`・InstallSnapshot 受信のすべてで、既存と同じ persist 失敗ロールバックの規律で行う。`ApplyMsg.ConfigChange` で構成エントリを state machine に印付きで渡し（捨てない）、KV は no-op と同様に skip しつつ `lastAppliedIndex` を進める（ReadIndex の追いつき待ちが止まらないため）。**quorum**（`3a82a6a`）: `ClusterConfig.QuorumReached` が joint なら旧・新それぞれの過半数を要求する。`startElection`／`requestVoteFromPeer`（投票を「誰が投票したか」の集合に変更）、`updateCommitIndex`（index ごとに MatchIndex ≥ n の集合）、`ReadIndex`／`confirmLeadership`（ACK の集合）、`sendHeartbeats`／`initializeLeaderState`（構成のメンバー列挙）がすべてこれを通る。あわせて §6 末尾の妨害対策 2 つ: `RequestVote` は「最小 election timeout 以内に leader から受信していれば term を上げずに無視」し、構成に自分が居ないノードは立候補しない。**管理 API**（`49e513e`）: `RaftState.ProposeConfigChange` が leader で C_old,new を追記し、以後は commit 進行が駆動する（`advanceConfigChangeLocked`: joint が commit されたら C_new を追記、C_new が commit されたら C_new に居ない leader は `becomeFollowerLocked` で step down）。同時 1 件のみ（`ErrConfigChangeInProgress`）、当該 term に commit 済みエントリが無い間は拒否。HTTP は `POST /cluster/add`／`POST /cluster/remove`（leader 限定・follower は 503 + `X-Raft-Leader`）と `GET /cluster/config`。構成にアドレスが入るので transport の peer 表は構成から追従する（`RaftNode.SetPeerAddressSink`、event loop から発行）。**snapshot**（`54fba63`）: `InstallSnapshotArgs.Config`（omitempty）で「envelope の境界時点の構成」を送る — leader の現在の構成ではない（境界より上のエントリは後から複製されるため）。受信側は `SnapshotConfig` に採用して現在の構成を再導出し、persist 失敗時は他と一緒にロールバックする。回帰テスト `raft/clusterconfig_internal_test.go`、`raft/quorum_internal_test.go`、`raft/membership_internal_test.go`、`raft/snapshotconfig_internal_test.go`。**残る制約**: learner／non-voting の追いつき段階は未実装（R20）
| R15 | InstallSnapshot は `Data []byte` を一括転送するのみで offset/done によるチャンク転送・再送・中断からの再開がない。大容量 snapshot は一括メモリ確保・一括 RPC になる | P2 | ✅ FIXED | `c8c87d0`（`InstallSnapshotArgs` に `Offset`/`Done`、`InstallSnapshotReply` に「次に期待する offset」を追加。いずれも `omitempty` なので offset 0・done true の 1 chunk は従来メッセージ + `"done":true` と同じで、`Serialize*`/`Deserialize*` と HTTP transport は構造体全体の JSON 変換なので変更不要）／ `3ad0220`（受信側が Figure 13 の受信ルール 2–4 を実装。途中状態は `RaftState.pendingChunks`（`snapshotAssembly`）にメモリ上だけで持ち、**done が来るまで Raft 状態・KV・ディスクを一切変更しない** — R3 の順序不変条件（payload durable → 境界 durable → applier へ引き渡し）は組み立て済み payload に対して従来どおり 1 回の `rs.mu` 区間で走る。term 処理・election timer reset・R5 ガードは chunk ごとに行う。offset が buf の末尾と一致しない chunk は拒否し reply に期待 offset を返す。途中状態は `becomeFollowerLocked`（term/leader 変化）と `Stop`（停止）で破棄）／ `b3fbdbb`（送信側 `streamSnapshotToPeer` が envelope を `snapshotChunkSize`（既定 64 KiB）で分割して順に送る。`installSnapshotTimeout` は 1 chunk あたりの上限になった。chunk 間で `stopCh`・降格/term 変化・応答 term・期待 offset を確認して中断し、全 chunk の ACK 後にだけ `MatchIndex`/`NextIndex` を前進させる（この点は R28・R29 で変更）。再開は実装せず、失敗時は次の tick が offset 0 から envelope を読み直して送り直す — 世代ごとの offset を leader が覚える必要がなく、受信側の offset 検査が古い round の chunk の混入を防ぐ）。**残る制約**: 受信側は payload 全体をメモリに溜めてから 1 回で atomic write するため、chunk 化が抑えるのは 1 RPC のサイズと所要時間（= peer ごとの in-flight スロット占有時間）であって、両端のピークメモリではない。snapshot 送信中にその peer への heartbeat が止まること自体も未解消（PR #26 のフォローアップ）。回帰テスト `raft/snapshotchunks_internal_test.go`、`raft/sendsnapshot_internal_test.go`、`tests/unit/snapshot_test.go` |
| R16 | `config/config.go:23-38` の `SnapshotInterval` は宣言されているが読み出し側で使われていない（自動 snapshot のトリガーは `maxRaftState` のみ）。`LoadConfig`（`:61-83`）はファイルにないフィールドをゼロ値のまま `Validate` に渡すため、`DefaultConfig()` の既定値を経由しない設定ファイルは意図せず起動を拒否されうる | P3 | ✅ FIXED | `5aff2e6`（`raft.Timing` と functional option `raft.WithTiming` を新設し、`NewRaftStateWithPersister`/`NewRaftNodeWithPersister` は可変長 `opts ...Option` を追加するだけで既存呼び出し元を一切変更せずに済ませた。`RaftState.timing` を `newRaftState` の乱数計算と `resetElectionTimerLocked` が読み、RequestVote の §6 妨害対策（`raft/rpc.go:123`）も `minElectionTimeout` 定数から `rs.timing.ElectionTimeoutBase` に切り替えた（定数は `DefaultTiming` の既定値定義としてのみ残存）。`RaftNode.run` の tick 周期も固定 `raftTickInterval` から `RaftState.HeartbeatInterval()` に変更し、`HeartbeatTimeout` が実際に heartbeat 頻度を左右するようにした。`main.go` の `resolveConfig` 後、`cfg.ElectionTimeout` を base・同じ長さの jitter（結果として `[base, 2*base)`、既定 150-300ms は不変）、`cfg.HeartbeatTimeout` を heartbeat interval として `raft.WithTiming` に渡す。`Validate` に `election_timeout >= 2*heartbeat_timeout`（論文 §5.2）を追加。`SnapshotInterval`/`LogLevel` は構造体コメントで「予約・未使用」と明記し、フィールドと JSON キーはそのまま維持。`LoadConfig` は `DefaultConfig()` を土台に JSON を上書きする形に変更し、ファイルが省略したフィールドは既定値のまま残るようにした。テスト: `config/config_test.go`、`raft/timing_internal_test.go`） |
| R17 | CI (`.github/workflows/ci.yml:37-41`) は `./tests/unit/...` と `./tests/integration/...` のみを `-race` 実行し、`./...`（各パッケージ直下の `_test.go`、例: `raft/installsnapshot_internal_test.go`）を対象にしない。また `tests/integration/cluster_test.go:393` の `break` は `select` から抜けるだけで外側の `for` ループを抜けないため、timeout 後も残りの `done` 受信を待ち続ける（意図した「テスト失敗で即座に打ち切る」動作になっていない） | P3 | ✅ FIXED | `19bdb37`（CI の 2 ステップを `go test -v -race -timeout=10m -coverprofile=coverage.txt -covermode=atomic ./...` の 1 ステップに統合、全パッケージ直下のテストを `-race` 対象化）、`91b0f7c`（`tests/integration/cluster_test.go` の timeout `break` をラベル付き `break waitLoop` に変更し、外側の for ループを確実に抜けるよう修正。SA4011 解消） |
| R18 | `examples/benchmark/benchmark.go` の read ワークロードはヒットしない: `populateInitialData`（`:152-162`、鍵生成は `:157`）が `i` を種に `Operations/populateFraction` 件を書き込む一方、読み取り側 `worker`（`:184-222`、鍵生成は `:201`）は `r.Intn(config.Operations/populateFraction)` で毎回ランダムな種を選ぶ。`generateKey` の乱数サフィックスは呼び出しごとに RNG ストリームが進むため、同じ数値シードでも書き込み時と読み取り時で鍵文字列が一致せず、GET はほぼ確実に 404 になる。成功率・引数検証・失敗統計もない | P3 | ✅ FIXED | `3438f81`（鍵生成を `examples/benchmark/keys.go` の純粋関数 `keyForIndex(index, keySize)` に切り出し、preload・read・write すべてがこれを使うようにした: preload は `[0, preloadCount)` を書き込み、read はその preload が先頭から連続して書き込めた件数（最初の失敗で preload を打ち切る）`[0, preloaded)` から index を引き、write は `preloaded` より上の専用カウンタで採番するため read の対象と衝突しない。`Stats` に HTTP ステータス別の内訳（2xx/404/503/other 4xx/5xx/transport error）を追加し、read の 404 は失敗として数える。`printResults` に成功率（%）と内訳を出力するようにした。`validateConfig` で `ops`/`concurrency`/`value-size`/`report-interval` の正数、`read-ratio` の `[0,1]`、`duration >= 0`、`key-size` が prefix + 想定される最大 index の桁数を満たすことを検証し、不正なら `flag.Usage()` を出して exit code 2 で終了する。鍵生成を別ファイルに切り出したため `go build benchmark.go` 単体ビルドは失敗するようになり、`go build .` に案内を変更（CLAUDE.md・README.md・`examples/benchmark/README.md`）。`examples/simple-cluster/start.sh`／`demo.sh` の `jq -r '.leader // "unknown"'` は `.leader` が空文字列（leader 未確定）のとき `""` を返し `"unknown"` にならない不具合があり、`demo.sh` の leader failover 検出ループでは「未確定」を「確定した」と誤認してループを早期終了させていたため、`if (.leader // "") == "" then "unknown" else .leader end` に修正。`start.sh` の例示コマンドも固定 `node1:9080` ではなく実際の leader のポートを表示するようにした。テスト: `examples/benchmark/keys_test.go`。フォローアップ 2 件: `9fdf776` — `populateInitialData` は成功件数を返していたため、preload 途中の失敗（例: index 3 だけ失敗）があると read 範囲 `[0, preloaded)` に未書き込みの index が入り、書き込めた末尾の index が範囲外になる同種の不整合が preload 自身に残っていた。最初の失敗で打ち切り、連続して書き込めた先頭区間の長さを返すよう修正。`d075a5d` — `demo.sh` に未修正のまま残っていた 2 箇所（Step 4 の表示、Step 7 の kill 対象特定）にも同じ guard を適用し、Step 7 は leader が確定するまで数回リトライし、それでも不明なら node3 決め打ちで kill せずに failover テストをスキップするよう変更） |
| R20 | learner（non-voting member）の追いつき段階が未実装。`ProposeConfigChange` で追加されたサーバーは C_old,new がログに届いた瞬間から quorum の一員として数えられるため、ログが大きく遅れているサーバーを追加すると、そのサーバーが追いつくまでクラスタの commit が遅くなる（最悪の場合、旧構成の 1 台が同時に落ちると quorum を失う）。論文 §6 が "new servers join as non-voting members" として挙げている availability gap そのもの。R14 の修正作業中に、明示的な範囲外として起票 | P2 | ✅ FIXED | `37a60f5`（raft）/ `40f92cf`（HTTP API）/ `534680b`（レビュー指摘の修正: 既存 voter のアドレス変更が learner 化されてしまう不具合と、`sendHeartbeats` の防御的な role 再確認）。**state**: `ClusterConfig.Learners`（`json:"learners,omitempty"`、nodeID→addr）を新設。learner は `Members()` に含まれるので AppendEntries／heartbeat／InstallSnapshot の送信先になり `syncLeaderPeersLocked` が `NextIndex`/`MatchIndex` を与えるが、**`QuorumReached` は一切変更していない**（`Voters`／`OldVoters` しか見ない）ため quorum 計算は learner の有無で変わらない — これが安全性の要で、`raft/learner_internal_test.go` の `TestLearnersDoNotChangeQuorum` が単一・joint 両方で直接検証する。`IsVoter` は learner に false を返すので既存の立候補ゲート（`raft/node.go:100`）だけで立候補せず、`RequestVote` は自分が learner なら `VoteGranted=false` を返して `VotedFor` も消費しない（博士論文 §4.2.1）。`Contains` は learner を含む（「構成に参加している」の意味）。**追加は 2 段階**: `ProposeConfigChange(add=true)` は joint ではなく「`Voters` 不変・`Learners` に 1 件足した単一構成」を追記する（voter 集合が動かないので二重過半数で守るものが無い）。同時 1 変更の規律は維持され、learner が居る間の追加・voter 削除は `ErrConfigChangeInProgress`。例外は**その learner の削除**だけで、これが追いつかない追加を取り消す唯一の手段（これも単一構成）。**昇格**: `promoteCaughtUpLearnerLocked`（`raft/membership.go`）を、`MatchIndex` を前進させた直後の同じ `rs.mu` 区間から呼ぶ — AppendEntries 応答（`raft/rpc.go` の `replicateToPeer`、`updateCommitIndex` の直後。同じ応答で構成エントリが commit されたケースを拾うため）と snapshot ACK（`sendSnapshotToPeer`）の 2 箇所。`MatchIndex[learner] >= lastAbsLogIndex()` かつ learner を導入した構成エントリが commit 済み・非 joint なら、learner を `Voters` へ移した C_old,new を `appendConfigEntryLocked` で追記し、以後は既存の `advanceConfigChangeLocked` が C_new まで運ぶ。persist 失敗は追記をロールバックしてログのみ、次の応答で再試行（`advanceConfigChangeLocked` と同じ扱い）。applyCh には触れない（B3 不変）。**構成は従来どおりログから再導出**されるので、learner を足したエントリが切り詰められれば learner も消える（`recomputeConfigLocked`）。**副次の修正**: `sendHeartbeats` は commit index の再評価を「peer が 0 件のとき」ではなく毎回行うようになった — learner が member になったことで、voter 1 台のみの leader が learner を抱えると peer が非 0 になり、自分が過半数であるにもかかわらず learner を導入した構成エントリを永久に commit できなくなるため。**簡略化**: 「追いついた」の判定は上記 1 回の観測で、博士論文の「複数ラウンド・最後のラウンドが election timeout 以内」（＝追随**し続けられるか**を測る）は実装していない。早すぎる昇格は起きないが、**遅れる方向のコストは実在する**: `lastAbsLogIndex()` は要求送信時ではなく応答処理時に読むため、往復の間にクライアント書き込みが 1 件入るだけで、送信時点では追いついていた learner の足元から末尾が動く。書き込みが continuous なクラスタでは健全な learner が往復 1 回分だけ遅れ続け、**書き込みが途切れるまで昇格しない**（途切れれば次の応答で昇格する）。その間クラスタ自体は影響を受けない（learner は quorum に数えられない）が、構成変更は完了しないので次の変更も受け付けない。運用上は書き込み負荷が低いときに追加するか、次の lull まで待つ（この判定は R22 で round 方式に置き換えた）。**不変条件**: 「同一サーバーが `Voters` と `Learners` の両方に入ることはない」（`ClusterConfig` の doc comment に明記、`raft/learner_internal_test.go` で全経路を検証）。破ると `QuorumReached` は数えるのに `IsVoter`／`RequestVote` は non-voting として扱うという矛盾が起きる。既存 voter を別アドレスで `/cluster/add` した場合は **learner にせず** joint でアドレスだけ更新する（`534680b`）。**範囲外**: 恒久的な learner（read replica）。learner は昇格待ちの一時状態であり、出口は昇格か削除の 2 つだけ。これにより R14 行末尾の「残る制約: learner／non-voting の追いつき段階は未実装（R20）」は解消された。回帰テスト `raft/learner_internal_test.go`、`main_test.go` の `TestClusterAddReportsTheServerAsALearner` |
| R19 | `RaftNode.Kill` は done を閉じるだけで run goroutine と replication goroutine の終了を待たない。呼び出し側が Kill 直後に `kvs.Close()` で applyCh を閉じると、進行中の tick／応答処理が閉じた applyCh に送信し `panic: send on closed channel` になる。CI（macOS）で `TestFullSystemPersistence_CrashAndRecover` が不安定失敗（PR #24 の run 34011107561）。監査 §4 P1-3（B3 と shutdown lifecycle）の範囲 | P1 | ✅ FIXED | `7c96f14`（`RaftState` が `stopCh` と `WaitGroup` を持ち、goroutine の起動は `spawn`（`raft/state.go`）の 1 経路に統一。対象は applier・`RaftNode.run`・`replicatePeerOnce`・`requestVoteFromPeer`・ReadIndex の `confirmLeadership` heartbeat・`TriggerSnapshot` の圧縮。`Kill` は `sync.Once` で冪等、`RaftState.Stop` で全 goroutine の終了を待ってから返る。Stop 開始後は `spawn` が false を返して何も起動せず、予約を持つ 2 箇所（`sendHeartbeats` の replication slot、`confirmLeadership` の results 枠）は自分で解放する。applier の送信は停止シグナルを先に見るので Kill 後は 1 件も送らない）＋ `13570d5`（`main.go` の停止順を HTTP API → transport → `Kill` → `kvs.Close()` に変更）。回帰テスト `raft/shutdown_internal_test.go` |
| R21 | `main_test.go:45-48` の `newTestHTTPServer` の `t.Cleanup` が `kvs.Close()` → `node.Kill()` の順で、`main.go` が R19（`13570d5`）で定めた停止順「`Kill` → `Close`」の逆。`Kill` が返る前に applyCh が閉じられるため、`TestHandleKVBatchPathReturns501` が `-race` で稀に失敗する（PR #33 の作業中にも 1 回再現、単独再実行では成功）。テストヘルパー限定で、本体コードの欠陥ではない | P3 | ✅ FIXED | `0c467a1`。`node.Kill()` を先に呼ぶように入れ替えた。PR #35 の macOS CI が落ちた原因もこれ（スタックが一致）。`go test -race` の反復で、修正前は 9 プロセスすべてが data race で失敗し、修正後は 8 プロセス（各 80 回）すべてが成功した（race detector は同じ競合を 1 プロセスで 1 回しか報告しないので、回数ではなくプロセス数で比べる）。`tests/unit/kvstore_test.go` と `duplicate_detection_test.go` にも逆順の停止が 4 箇所あるが、書き込みの適用を待ってから閉じるので送信は残っておらず、反復しても失敗しないため変更していない |
| R22 | learner の昇格判定（`promoteCaughtUpLearnerLocked`、R20）は応答処理時の `MatchIndex[learner] >= lastAbsLogIndex()` の 1 回観測だった。`lastAbsLogIndex()` を要求送信時ではなく応答処理時に読むため、往復の間にクライアント書き込みが入ると末尾が動き、書き込みが継続するクラスタでは健全な learner が往復 1 回分遅れ続けて書き込みの切れ目まで昇格しない。その間クラスタ自体は影響を受けない（learner は quorum に入らない）が、構成変更が完了せず次の変更も受け付けない。R20 で「簡略化」として意図的に採った基準で、安全性ではなく liveness の項目 | P3 | ✅ FIXED | `91421f7`。博士論文 §4.2.1 の round 方式にした: 要求送信時のログ末尾（目標）まで届き、所要時間が `ElectionTimeoutBase` 未満なら昇格する。AppendEntries は毎回ログの末尾まで送るので 1 要求がそのまま 1 round になり、目標と開始時刻は `replicateToPeer` のローカル変数で足りる（`LeaderState` には持たない）。learner を導入した構成エントリより前に始まった round は数えない（同じサーバーを外して足し直したときの古い応答を除くため）。snapshot ACK からは昇格させない — 境界までしか届かず round にならないので、次の tick の AppendEntries が判定する。もう 1 つの候補だった「目標を `CommitIndex` にする」は採らなかった: voter が 1 台のクラスタでは leader が自分の書き込みを即座に commit するため末尾と同じになり、シミュレーションで 1→2 台の拡張が 20 seed すべてで飢えたままだった（round 方式は voter 1 台・3 台とも全 seed で約 110ms 以内に昇格）。テスト: `sim/replication_test.go` の `TestLearnerIsPromotedUnderWrites`、`raft/learner_internal_test.go` の `TestLearnerIsNotPromotedByAWeakRound` |
| R23 | `sendSnapshotToPeer`（`raft/rpc.go`）は全 chunk の ACK 後に `MatchIndex`/`NextIndex` を進めるが `updateCommitIndex()` を呼ばなかった（AppendEntries 応答経路の `replicateToPeer` は呼ぶ）。snapshot ACK だけで quorum が満たされるケース（過半数を構成する 1 台が snapshot 経由で追いついた等）では commit の前進が次の heartbeat tick（R20 以降は `sendHeartbeats` が毎 tick 再評価する）まで遅れる。R20 以前からの非対称で、安全性ではなく latency の項目 | P3 | ✅ FIXED | `03b5ab3`。`MatchIndex` 前進の直後に `rs.updateCommitIndex()` を呼ぶ。commit → `advanceConfigChangeLocked` → 降格で `rs.leader` が消えうるので、呼び出し後に leader 状態を前提にしないこと（いまは後続の処理が無い）。**修正時に分かったこと**: 左の「snapshot ACK だけで quorum が満たされるケース」は、稼働中の leader では起きない。leader の snapshot は自分が commit 済みの範囲しか含まず、それより新しい snapshot がディスクに残っていても（R3 の crash 後など）境界以下は前の term のエントリなので、§5.4.2 により数えられない。したがって実際の遅延は無かったことになり、この修正の意味は 2 つの応答経路の規則をそろえることにある。テスト（状態は手で組み立てる）: `raft/sendsnapshot_internal_test.go` の `TestSnapshotAckReevaluatesCommitIndex`、`TestSnapshotAckMayDemoteTheLeader`。**その後**: R28 の修正（`3390782`）で snapshot の応答は `MatchIndex` を動かさなくなり、進捗が動く経路は AppendEntries の応答だけになった。規則が 1 つで済むので、この呼び出しと 2 つのテストは外した |
| R24 | InstallSnapshot の送信は `replicateToPeer` → `sendSnapshotToPeer` の中で行われ、その peer の replication slot（`LeaderState.inFlight`、`499c4b8`）を転送完了まで占有する。転送中その peer には AppendEntries（heartbeat と commit index の更新）が一切届かなかった。受信側は chunk ごとに `becomeFollowerLocked` で選挙タイマーを再始動するので転送が進んでいる限り選挙は起きないが、chunk の間隔が election timeout を超えると heartbeat の代わりが無く立候補しうる。ReadIndex の確認 heartbeat（`confirmLeadership`）は slot の外なので読み取りには影響しない | P3 | ✅ FIXED | `545e193`。転送中の peer には、tick ごとに転送と並行して空の AppendEntries（`sendBareHeartbeat`）を送る。slot（`peerSlot`、`raft/state.go`）は round・snapshot・heartbeat の 3 つの印を持ち、peer の進捗を動かす RPC（通常の AppendEntries か snapshot 転送）は従来どおり常に 1 本、heartbeat も 1 本まで。heartbeat は `PrevLogIndex=0`・エントリ無し・`LeaderCommit=0` で、応答は term だけを見るので、`MatchIndex`/`NextIndex` の単調性は変わらない。もう 1 つの候補「chunk 間に heartbeat を挟む」は採らなかった: 受信側は chunk を受け取るだけで選挙タイマーを再始動するので、問題になるのは 1 つの chunk が届くまでに election timeout を超える場合で、挟む隙が無い。**修正前の実害**: シミュレーションで chunk に 1 秒かけると、遅れた follower が立候補を繰り返して健全な leader を降ろし続け（4 秒で交代 4 回）、転送は終わらなかった。あわせて、slot を取得時のポインターで解放するようにした（以前は、前の任期から残った round が終わるときに現在の任期の slot を解放し、同じ peer へ 2 本目が始まりえた）。テスト: `sim/snapshot_test.go` の `TestFollowerDoesNotCampaignDuringASlowSnapshot`、`raft/peerserialization_internal_test.go` の `TestStaleRoundDoesNotReleaseTheNextSlot` |
| R25 | InstallSnapshot 受信側の `pendingChunks`（`raft/state.go`、`snapshotAssembly`）は payload 全体をメモリに蓄積し、サイズ上限も idle timeout も無かった。破棄されるのは term／leader の変化、leader による offset 0 からの再開、snapshot が適用済み以下になった場合、停止時の 4 つだけだった（`discardSnapshotAssemblyLocked` の呼び出し元）。同じ leader・同じ term のまま転送が途中で止まると部分 payload を保持し続けた。同一クラスタ内で leader を偽装できない前提では資源の項目であり安全性の項目ではない。送信側のピークメモリも payload 1 本分（R15 の既知の制限） | P3 | ✅ FIXED | `8b3152c`。最後に chunk を受け入れた時刻を `snapshotAssembly.lastChunkAt` に持ち、`handleTick` から呼ぶ `dropStalledSnapshot` が、`snapshotIdleTimeout`（10 秒 = `installSnapshotTimeout` の 2 倍）のあいだ次の chunk が来なければ破棄する。あとから続きが届いても offset 0 からのやり直しを求めるだけなので安全。起票時の案「election timeout の数倍」は採らなかった: 送信側は 1 chunk の応答を最長 5 秒待つので、それより短いと遅いだけの正常な転送を捨てる（750ms にすると、chunk に 1 秒かかる転送がシミュレーションで終わらなくなった）。**サイズの上限は設けない**（2026-12-28 に決定）: `MaxRaftState` はバイト数ではなくコマンドの件数で、期待 snapshot サイズは導けない。KV ストアはデータ全体をメモリに持つので、上限を付けても必要なメモリは減らず、超えた follower が追いつけなくなるだけである。受信中に payload 1 本分のメモリを使う点は変わらない（`docs/log-compaction.md` の Streaming 節）。テスト: `raft/snapshotchunks_internal_test.go` の `TestStalledSnapshotIsDropped`、`sim/snapshot_test.go` の `TestFollowerDoesNotCampaignDuringASlowSnapshot`（1 chunk 4.9 秒の転送が捨てられないこと） |
| R26 | `AppendEntries`（`raft/rpc.go`）は冒頭の `becomeFollowerLocked` で term 変更の persist に失敗すると `Success=false` を返すが、`ConflictIndex`/`ConflictTerm` を設定しなかった（ゼロ値のまま）。leader 側の `handleReplicationConflict` は `ConflictTerm == -1` 以外を「衝突 term」として扱い、term 0 のエントリは存在しないので `NextIndex = ConflictIndex = 0` → 下限 1 に丸められ、次の round は先頭からの全ログ再送（圧縮済みなら snapshot 送信）になる。follower の一時的な storage エラー 1 回で復旧コストが最大化する。R13 は境界 term 照合と commit 上限を扱い、この経路は対象外だった | P3 | ✅ FIXED | `4554f72`。応答に `ConflictTerm = -1`、`ConflictIndex = args.PrevLogIndex + 1` を入れ、leader が `NextIndex` を動かさず同じ位置から再試行するようにした。R13-4 で直した append 失敗の応答と同じ値なので、`AppendEntriesReply.retryFromSamePosition` にまとめた。`Success=false` のままなので R2 の規律（persist 前に ACK しない）は変わらない。テスト: `sim/replication_test.go` の `TestFailedTermSaveDoesNotResendTheLog`（修正前は、1 件しか欠けていない follower に全ログ 22 件を送っていた） |
| R27 | 当選時 no-op の保存に失敗すると `appendNoOpLocked`（`raft/noop.go`）はログに残して続行し、以後 no-op を再試行しなかった。その term のエントリが無いので、クライアントの書き込みが来るまで commit index が進まず、その間 ReadIndex と `ProposeConfigChange` は `ErrNoCurrentTermCommit` を返し続け、再起動した leader の state machine は空のままだった。安全性ではなく liveness の項目 | P3 | ✅ FIXED | `581fea2`。`retryNoOpLocked`（`raft/noop.go`）を `sendHeartbeats` の先頭で呼び、ログ末尾が現 term のエントリでなければ no-op の追記を tick ごとに再試行する。ログの term は減らないので、末尾だけ見れば現 term のエントリの有無が分かる。クライアントの書き込みが先に入っていれば追記しない。再試行の失敗はログに出さない（最初の失敗だけ残る）。`sim/` のランダム障害で発見（2026-12-24、seed 1162）。テスト: `sim/crash_test.go` の `TestLeaderRetriesItsNoOp`、および書き込みなしの収束を求めるようにした `chaos` |
| R28 | follower に入っていない snapshot を、leader が「入った」とみなす。`InstallSnapshotReply`（`raft/rpc.go`）は term と次の offset しか持たず、受信側の `InstallSnapshot` は最後の chunk（`Done`）で失敗しても成功時と同じ応答を返す。送信側の `streamSnapshotToPeer` は `Done` への応答なら中身を見ずに成功とし、`sendSnapshotToPeer` がその follower の `MatchIndex`/`NextIndex` を snapshot の境界まで進める。引き金は 4 つ: (1) payload の保存失敗、(2) Raft 境界の persist 失敗（`adoptSnapshotBoundaryLocked`）、(3) term の persist 失敗（`becomeFollowerLocked`。1 chunk で終わる snapshot だけ。複数 chunk なら最初の chunk で offset が合わず打ち切られる）、(4) 最後の chunk が届く前に follower が再起動し、受信済みの chunk を失った場合（`acceptSnapshotChunkLocked` は offset 0 からのやり直しを求めるが、その値は成功時の応答と区別できない）。**影響**: `MatchIndex` が「follower が確かに持っている位置」でなくなる。R22 の修正（`91421f7`）より前は、データを持たない learner がこの応答だけで voter に昇格した（voter 1 台に 1 台足す場合、commit には両方が要るので、その follower が直るまで書き込みが止まりうる）。修正後に確認できた影響は進捗の誤りだけである: 次の AppendEntries が `PrevLogIndex` の照合で拒否されて `NextIndex` が戻り、snapshot を送り直す。故障が続くあいだ learner は昇格せず、直れば次の round で入る。commit 済みのデータが失われる経路は見つかっていない（snapshot が覆うのは leader が commit 済みの位置までなので、誤った `MatchIndex` は新しい commit の票にならない）。ただしコードを追った範囲の結論で、**網羅的な検証ではない** | P3 | ✅ FIXED | `3390782`。snapshot の応答では `NextIndex` だけを境界の先へ進め、`MatchIndex` は動かさない。次の AppendEntries は `PrevLogIndex` が snapshot の境界になるので、follower が受け入れればそこまで持っている証拠になり、そこで初めて `MatchIndex` が進む。拒否されれば `NextIndex` が戻り、snapshot を送り直す。応答の形を変えずに 4 つの引き金をまとめて塞ぐ。`MatchIndex` を動かすのは AppendEntries の成功応答だけになったので、R23 で足した `updateCommitIndex` の呼び出しは不要になり、外した。もう 1 つの候補だった「応答に、入ったことを示す印を足す」は採らなかった: 印を返さない旧版の follower が混ざると、送り直しが終わらない。`MatchIndex` が進むのは round 1 回分遅れるが、snapshot の範囲は commit 済みなので commit は遅れない。故障が続くあいだ snapshot を送り直し続ける点は変わらない（間隔を空ける仕組みは無い）。テスト: `raft/sendsnapshot_internal_test.go` の `TestFailedInstallIsNotCounted`（引き金 1–3）、`sim/snapshot_test.go` の `TestSnapshotWithLostChunksIsNotCounted`（引き金 4）。どちらも修正前は失敗する |
| R29 | R28 の逆で、follower に入った snapshot を、leader が「入った」と認識できない。最後の chunk の応答が失われる（またはその応答の前に follower が再起動する）と、leader は次の tick で offset 0 から送り直す。follower は snapshot を持っているので最初の chunk を R5 のガードで無視し、offset 0 を返す。`streamSnapshotToPeer` はこれを「先頭からやり直せ」と読んで打ち切るので、同じ chunk を tick ごとに送り続け、その follower は leader が替わるまで追いつかない（故障に耐えられる台数が 1 台減り、learner なら昇格せず構成変更が終わらない）。2 chunk 以上（64 KiB 超）の snapshot だけで起きる。1 chunk なら最初の chunk が最後の chunk でもあり、応答だけで成功とみなされていた。データは失われない | P2 | ✅ FIXED | `318a3e8`。R15（`b3fbdbb`）から入っていた不具合で、R28 の修正を確かめるランダム障害の探索（2026-12-30、`sim/` を使った使い捨てのテスト。転送中の follower に crash・保存失敗・遅延を与える）が見つけた。原因は R28 と同じで、応答からは follower が snapshot を持っているかどうかが分からないこと。直し方も同じで、follower が chunk を拒否したときも `NextIndex` を境界の先へ進め、次の AppendEntries に答えさせる。持っていれば受け入れられて追いつき、持っていなければ拒否されて最初から送り直す。chunk を途中で失った follower の送り直しは round 1 回分遅くなる。RPC が失敗したときは従来どおり何も動かさず、次の tick でやり直す。テスト: `raft/sendsnapshot_internal_test.go` の `TestLostReplyToTheLastChunk`。修正後、同じ探索は 3,000 seed（crash 約 12,600 回）で、`MatchIndex` が follower のディスク上のログ末尾を超えることも、追いつかないことも無かった |

## 注記（レビュー後に判明した事実）

1. **B1 修正のトレードオフ（B3 として `f873d9b` で解消済み）**: ブロッキング送信化により、
   applyCh 逆圧時（例: applyLoop 内の同期スナップショット保存中）は rs.mu 保持のまま全 RPC・
   選挙処理が停止する liveness 問題に転化していた。専用 applier goroutine への分離（TODO.md
   の項目 2.5）でこれを解消した。送信がブロッキングであること自体は変わっていない — B1 の
   安全性（コミット済みエントリを落とさない）はそのままで、ブロックする場所がロックを持たない
   goroutine に移っただけである。付随して `LastApplied` の意味が「state machine に届いた」から
   「applier が確保した」に変わった（`raft/applier.go` の `takeApplyWork` 参照）。volatile な
   状態なので crash 時の扱いは従来どおり（境界まで巻き戻り、ログから再適用される）。
2. **`2a35ce9` の副作用（R2 として `c362ae4` で修正済み）**: AppendEntries でメモリ上のログを
   切り詰め+追記した後に persist が失敗すると `Success=false` を返すが、メモリとディスクの
   不一致が次回 persist 成功まで残っていた。
   **訂正（2026-09-06 再監査、R2）**: 「安全側」なのは persist が失敗した*その*要求への応答
   （`Success=false`）に限る。同一要求がリトライされた場合、`mergeLogEntries` は前回の
   （未永続の）メモリ上の追記と比較して「既に一致」と判定して `false` を返すため、persist 呼び出し
   自体がスキップされ、`Success=true` が返っていた。
   **修正済み（`c362ae4`）**: persist に失敗した AppendEntries は merge 前のログへロールバック
   するようになり、この不一致はハンドラを抜ける時点で残らない。したがって再送も改めて merge →
   persist を通り、成功するまで `Success=false` が返る。「変更のない duplicate 要求は persist
   しない」最適化は、メモリとディスクが一致している前提が成り立つため維持されている。同種の不一致が
   残っていた InstallSnapshot 受信経路も `0695b95`（R3）で同じ規律に揃えた（注記 6）。
3. **RequestVote の persist 失敗時**: メモリ上の VotedFor は保持したまま `VoteGranted=false`
   のみ返す。同一 term 内の再投票を防ぐ安全方向の意図的設計（`raft/rpc.go:94-104` のコメント参照）。
4. **A6 が CI で検出されなかった理由（解消済み）**: 旧統合テストは `fakeSnapshotter` を使い、
   (i) SetSnapshotter 未配線、(ii) インターフェース非互換、(iii) V2 形式 unmarshal 不整合の
   3 つのギャップをすべて迂回していた。`d0cbdc1`/`c516f54` で 3 ギャップを解消し、
   `tests/integration/snapshot_kvstore_wiring_test.go` が本番配線経路を検証するようになった。
5. **A7 修正で保持する suffix は backing array を共有する**: `logAfterSnapshot` は
   `persistent.Log` を再スライスして返すため（`TruncateLogAfter` と同じ方式）、破棄した
   エントリは配列上に残る。フォロワー受信経路であり E2（リーダー送信経路の race、`7e3eb61`
   で解消）とは別なので、この関数の戻り値をロック外へ持ち出す変更を加える際は改めて注意すること
   — E2 の対策（送信前のコピー）はこの経路には入っていない。
   なお R3（`0695b95`）の persist 失敗ロールバックは、この「上書きせず再スライスするだけ」
   という性質にそのまま依存している（保存しておいた slice header が有効な復元先になる）。
   `TruncateLogTo` の切り詰めも同様。
6. **InstallSnapshot の persist 失敗時（`0695b95` で解消）**: ログ置換・スナップショット境界・
   CommitIndex/LastApplied をメモリ上で更新した後に persist が失敗すると、適用は中止するが
   メモリ側の更新は残っていた（注記 2 と同種の不一致）。現在は R3 の修正で、persist 失敗時に
   Log／境界／CommitIndex／LastApplied をすべて呼び出し前の値へ戻す。ハンドラを抜ける時点で
   メモリとディスクが一致するという AppendEntries と同じ規律になった。ただし先に書いた
   KV payload（snapshot.json）はディスクに残る — これは意図的で、crash 状態を復旧可能な
   「snapshot が Raft より新しい」側に倒すための順序不変条件そのものである。
7. **R6 統一に伴う RequestVote の書き込み回数（`ac93fcb`）**: 高 term を見た時点で
   `becomeFollowerLocked` が term を persist し、投票を granted する場合はその後もう一度
   persist する（従来は末尾で 1 回）。選挙時のみ発生する 1 回分の増加であり、「応答前に
   durable」という規律を 1 箇所に置くためのトレードオフ。term persist が失敗しても
   ハンドラは抜けず投票判定まで進む — `persist()` は persistent state 全体を書くので、
   後段の書き込みが成功すれば term と vote の両方が durable になる。失敗した場合に
   メモリ上の VotedFor を保持するのは従来どおり（注記 3）。

## 修正の推奨順序

2026-07-07 報告書の推奨（B1 → C 群 → B2 → A 群 → D3/D1/D2 → D4/D5）はすべて完了し、
A 群（A1–A8）も A7 の修正で解消した。2026-09-06 再監査（グループ R）を踏まえた現在の推奨順は
`docs/raft-audit-2026-09-06.md` §6 のロードマップに従う:

1. 現状訂正のみ（文書・行番号・保証範囲） — 本 PR
2. ✅ 完了 — CI を `go test -race ./...` に拡大し、`tests/integration/cluster_test.go` の
   timeout `break` を修正（R17）
3. ✅ 完了 — R1（`Start` の atomic 化、`2c26b9a`）、R2（durable ACK、`c362ae4`）
4. ✅ 完了 — R3（世代整合・起動時検証、`0695b95`）、R4（payload/metadata の同一世代化、
   `f53617e`）、R5（古い snapshot の適用禁止、`156510a`）
5. ✅ 完了 — R6（`becomeFollowerLocked` への降格統一、`ac93fcb`）、E1（選挙タイマーの
   mutex 統一、`c5fdc0f`）、E2（送信エントリのコピー、`7e3eb61`）、peer 単位の送信直列化と
   進捗の単調化（`499c4b8`）
6. ✅ 完了 — B3（ordered applier、`f873d9b`）と shutdown lifecycle（R19・`7c96f14` /
   `13570d5`）
7. ✅ 完了 — R9（pending 登録順序、`29bf047`）、R10（client 直列化・`ErrResultUnknown`、
   `73e744f`）、R11（batch を未実装として拒否、`e71926a`）、R12（`-join` fail-closed・
   peers 検証、`9d411ba`）、R13（AppendEntries の境界 term 照合・commit 上限、`f0b0ba9` /
   `4d81414` / `ae33b52` / `87234ad`）
8. ✅ 完了 — R15（chunk transfer、`c8c87d0` / `3ad0220` / `b3fbdbb`）
9. ✅ 完了 — R14（joint consensus）を監査の推奨順どおり state（`9da332c`）→ quorum（`3a82a6a`）
   → 管理 API（`49e513e`）→ snapshot（`54fba63`）の 4 commit で実装
10. ✅ 完了 — R16（設定の raft への配線、`5aff2e6`）、R18（benchmark/examples の契約、
    `3438f81`）
11. ✅ 完了 — R20（learner／non-voting member の追いつき段階、`37a60f5` / `40f92cf` /
    `534680b`）。これをもって監査 §6 のロードマップ（監査由来の R1–R20）は完了
12. ✅ 完了 — フォローアップ R21–R27（すべて P3）
13. ✅ 完了 — R28（snapshot の応答だけで `MatchIndex` を進めない、`3390782`）、R29（入った snapshot を
    送り続けない、`318a3e8`）
