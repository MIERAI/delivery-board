package main

import (
	"slices"
	"sync/atomic"
)

// The board's own words (statuses, labels, gate checks, notes) in the configured language (config: language).
// The source text is the key, gettext style: zh is the source language and needs no catalog; another language is a
// catalog from the zh text to its translation, and text missing from it falls back to zh. A translated format string
// keeps the verbs of its key in the same order (words may move around them; TestCatalogs checks).
// Names that come from the configuration (pipelines, stages, steps, environments) are shown as written.

var languages = map[string]map[string]string{
	"zh": nil,
	"ja": ja,
}

func languageNames() []string {
	var out []string
	for k := range languages {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

var active atomic.Pointer[map[string]string]

// setLanguage: the catalog tr uses ("" or an unknown name = zh; the config is validated before).
func setLanguage(lang string) {
	m := languages[lang]
	active.Store(&m)
}

// tr: s in the configured language.
func tr(s string) string {
	if m := active.Load(); m != nil && *m != nil {
		if t, ok := (*m)[s]; ok {
			return t
		}
	}
	return s
}

var ja = map[string]string{
	// statuses (web.go words)
	"成功": "成功", "进行中": "進行中", "等人处理": "対応待ち", "失败": "失敗", "未开始": "未開始", "跳过": "スキップ",
	"无法观测": "観測不可", "已被取代": "置き換え済み",

	// header, list page
	"环境 %d/%d 健康": "環境 %d/%d 正常",
	"%d 个无法观测":    "%d 件 観測不可",
	"已复制":         "コピーしました",
	"复制":          "コピー",
	"全部":          "すべて",
	"环境":          "環境",
	"每条流水线现在的版本 · 点一行看它的门槛和 Promote": "各パイプラインの現在のバージョン · 行をクリックするとゲートと Promote",
	"流水线":                   "パイプライン",
	"#%d 等合并":               "#%d マージ待ち",
	"预算不符":                  "予算に不適合",
	"已同步":                   "同期済み",
	"落后 %d":                 "%d 件遅れ",
	"可以 promote":            "promote 可能",
	"等门槛: %s":               "ゲート待ち: %s",
	"预算":                    "予算",
	"%s 已经是 %s 的版本":         "%s は %s と同じバージョン",
	"候选":                    "候補",
	"落后 %d 个版本":             "%d バージョン遅れ",
	"改动类型(错误预算政策)":          "変更の種類(エラーバジェットのポリシー)",
	"fix / 可靠性":             "fix / 信頼性",
	"exception(例外)":         "exception(例外)",
	"理由(必填)":                "理由(必須)",
	"理由(可选)":                "理由(任意)",
	"在 GitHub 上 Promote":    "GitHub で Promote",
	"还不能 promote":           "まだ promote できない",
	"错误预算 %s(28d)":          "エラーバジェット %s(28d)",
	"promote 时写明理由(reason)": "promote 時に理由(reason)を書く",
	"只允许 change: fix(修复 / 可靠性改进,回滚也是)或 change: exception(明确的例外,写进 postmortem),都要写理由(reason)": "change: fix(修正 / 信頼性改善、ロールバックも)か change: exception(明示的な例外、postmortem に記録)のみ。どちらも理由(reason)が必要",
	"在 GitHub 上运行 promote 时填 change / reason": "GitHub で promote を実行するときに change / reason を入力",
	"无数据":         "データなし",
	"#%d 声明":      "#%d の申告",
	"不符合预算政策: %s": "予算ポリシーに不適合: %s",
	"交付历史":        "デリバリー履歴",
	"从改动(设计书 PR / 推送)到最后一个环境": "変更(設計書 PR / push)から最後の環境まで",
	"更新": "更新",
	"交付": "デリバリー",
	"触发": "起点",
	"开始": "開始",
	"耗时": "所要時間",
	"当前": "現在",
	"进度": "進捗",
	"还没有数据(启动后第一次收集需要几十秒)": "データはまだありません(起動後の初回収集には数十秒かかります)",
	"刚刚":      "たった今",
	"%d 分钟前":  "%d 分前",
	"%d 小时前":  "%d 時間前",
	"已全部上线":   "すべての環境に反映済み",
	"已包含在 %s": "%s に含まれた",
	"可以":      "可",
	"需要理由":    "理由が必要",
	"只允许修复":   "修正のみ可",

	// run page
	"状态":  "状態",
	"试一下": "試す",
	"用例 = 设计书里写的例子(预期基于用例自己的准备数据);实际返回来自 %s 环境的数据": "ケース = 設計書に書いた例(期待値はケース自身の準備データに基づく)。実際の応答は %s 環境のデータから",
	"环境里还没有这个 API(未上线或已撤回)":                        "この API はまだ環境にない(未リリースまたは取り下げ済み)",
	"请求":      "リクエスト",
	"用例预期":    "ケースの期待値",
	"实际返回":    "実際の応答",
	"(没有写预期)": "(期待値なし)",

	// steps and gates (collect.go, budget.go, board.go)
	"有新版本":                 "新しいバージョンがある",
	"已是 %s 的版本":            "%s と同じバージョン",
	"%s/%s · 运行 %s":        "%s/%s · 稼働 %s",
	"%s 健康":                "%s が正常",
	"在 %s 运行 ≥ %s":         "%s で %s 以上稼働",
	"已运行 %s":               "稼働 %s",
	"没有进行中的 promote":       "進行中の promote がない",
	"等合并":                  "マージ待ち",
	"%d 轮":                 "%d 回",
	"未触发":                  "未実行",
	"已关闭":                  "クローズ済み",
	"没有生成 PR":              "生成 PR なし",
	"随后续 release":          "後続の release に含まれる",
	"可以 promote(%s)":       "promote 可能(%s)",
	"%s 上线":                "%s 反映",
	"之后回滚到 %s":             "後に %s へロールバック",
	"无法观测 · git 已是 %s":     "観測不可 · git は %s",
	"同步中 · 运行 %s":          "同期中 · 稼働 %s",
	"、":                    "、",
	"无法观测(另一个集群)":          "観測不可(別のクラスタ)",
	"错误预算":                 "エラーバジェット",
	"剩余 %s(%s)":            "残り %s(%s)",
	"预算未知: Prometheus %s":  "予算不明: Prometheus %s",
	"正在快速消耗(%s): 先回滚":      "急速に消費中(%s): まずロールバック",
	"预算耗尽: %s":             "予算切れ: %s",
	"预算未知: %s 在 %s 没有 SLO": "予算不明: %s は %s に SLO がない",
	"预算未知: 没有数据 %s":        "予算不明: データなし %s",
	"change 只能是 %s":        "change は %s のいずれか",
	"错误预算 %s: promote 到 %s 需要写明理由(reason)":                               "エラーバジェット %s: %s への promote には理由(reason)が必要",
	"错误预算 %s: 只允许修复 / 可靠性改进(change: fix)或明确的例外(change: exception),都要写理由": "エラーバジェット %s: 修正 / 信頼性改善(change: fix)か明示的な例外(change: exception)のみ。どちらも理由が必要",
	"change: %s 需要写明理由(reason)":                                          "change: %s には理由(reason)が必要",
	"还没有查询过":                                                             "まだ問い合わせていない",
	"门槛没通过: %s":                                                          "ゲート不通過: %s",
	"没有这个 promote: %s/%s":                                                "その promote はない: %s/%s",
	"看板没有配置 PROMOTE_TOKEN: 请在 GitHub 上手动运行 workflow":                     "ボードに PROMOTE_TOKEN が設定されていない: GitHub で workflow を手動実行してください",
	"一分钟内刚发起过,请稍等":                                                       "1 分以内に実行済み。少し待ってください",
	"刷新失败,没有发起":                                                          "更新に失敗したため実行していない",
	"%s: 刷新暂停到 %s (显示的是暂停前的数据)":                                          "%s: %s まで更新を停止中(停止前のデータを表示)",
	"已发起 promote %s → %s,PR 一会儿就会出现(合并后上线)":                              "promote %s → %s を開始した。まもなく PR が出る(マージ後に反映)",
}
