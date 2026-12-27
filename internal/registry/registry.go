package registry

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// InputKind indicates whether a mode takes a query string or an absolute URL.
type InputKind string

const (
	InputQuery InputKind = "query"
	InputURL   InputKind = "url"
)

// MergeStrategy defines how the engine combines eligible providers for a mode.
type MergeStrategy string

const (
	StrategyFused      MergeStrategy = "fused"
	StrategyChain      MergeStrategy = "chain"
	StrategyRace       MergeStrategy = "race"
	StrategyRoundRobin MergeStrategy = "round-robin"
	StrategySingle     MergeStrategy = "single"
)

// StrategySpec describes one authoritative built-in dispatch algorithm.
type StrategySpec struct {
	Strategy    MergeStrategy `json:"strategy"`
	Summary     string        `json:"summary"`
	WhenToUse   string        `json:"whenToUse"`
	UsesCursors bool          `json:"usesCursors,omitempty"`
}

var builtinStrategies = []StrategySpec{
	{
		Strategy:  StrategyFused,
		Summary:   "并发多源 RRF（k=60）融合：同时请求前 N 家引擎并去重重排",
		WhenToUse: "追求高召回率、交叉印证与全面信息覆盖（通用搜索默认）",
	},
	{
		Strategy:  StrategyChain,
		Summary:   "顺序链式容灾：按优先级依次尝试，首家成功即收工，失败自动顺延",
		WhenToUse: "优先消耗主力或低成本引擎，同时保留多引擎容灾兜底",
	},
	{
		Strategy:  StrategyRace,
		Summary:   "并发竞速首达：同时派发前 N 家引擎，首个返回有效结果后立即取消其余请求",
		WhenToUse: "对首字节响应延迟极度敏感的实时查询或互动场景",
	},
	{
		Strategy:    StrategyRoundRobin,
		Summary:     "跨调用轮询均衡：每次调用按持久化游标轮换首位供应商，失败自动链式顺延",
		WhenToUse:   "希望在多家供应商之间均匀分摊免费额度或避免单家高频限流",
		UsesCursors: true,
	},
	{
		Strategy:  StrategySingle,
		Summary:   "单源直出：仅调用首位供应商，成败均不向后续供应商切换",
		WhenToUse: "精准调试某家供应商效果或严格锁定单源配额消耗",
	},
}

// BuiltinStrategies returns all built-in dispatch algorithms in canonical order.
func BuiltinStrategies() []StrategySpec {
	out := make([]StrategySpec, len(builtinStrategies))
	copy(out, builtinStrategies)
	return out
}

// IsBuiltinStrategy reports whether raw matches a built-in dispatch algorithm name.
func IsBuiltinStrategy(raw string) bool {
	clean := MergeStrategy(strings.ToLower(strings.TrimSpace(raw)))
	for _, spec := range builtinStrategies {
		if spec.Strategy == clean {
			return true
		}
	}
	return false
}

// Mode represents a canonical search or extraction mode.
type Mode string

const (
	ModeAuto      Mode = "auto"
	ModeGeneral   Mode = "general"
	ModeNews      Mode = "news"
	ModeAcademic  Mode = "academic"
	ModeScholar   Mode = "scholar"
	ModeCommunity Mode = "community"
	ModeExtract   Mode = "extract"
	ModeDeep      Mode = "deep"
)

// Named timing budgets (avoiding hardcoded inline duration literals at call sites).
const (
	BudgetGeneralAttempt   = 12 * time.Second
	BudgetGeneralDeadline  = 25 * time.Second
	BudgetGeneralStraggler = 6 * time.Second

	BudgetNewsAttempt   = 12 * time.Second
	BudgetNewsDeadline  = 25 * time.Second
	BudgetNewsStraggler = 6 * time.Second

	BudgetAcademicAttempt   = 15 * time.Second
	BudgetAcademicDeadline  = 30 * time.Second
	BudgetAcademicStraggler = 8 * time.Second

	BudgetScholarAttempt  = 15 * time.Second
	BudgetScholarDeadline = 30 * time.Second

	BudgetCommunityAttempt   = 15 * time.Second
	BudgetCommunityDeadline  = 30 * time.Second
	BudgetCommunityStraggler = 8 * time.Second

	BudgetExtractAttempt  = 20 * time.Second
	BudgetExtractDeadline = 45 * time.Second

	BudgetDeepAttempt   = 20 * time.Second
	BudgetDeepDeadline  = 45 * time.Second
	BudgetDeepStraggler = 12 * time.Second
)

// ModeSpec is the single source of truth for every concrete execution mode.
// Duration fields carry json:"-" because time.Duration marshals as nanoseconds;
// wire/CLI layers must serialize explicit .Milliseconds() values instead.
type ModeSpec struct {
	Mode           Mode          `json:"mode"`
	Input          InputKind     `json:"input"`
	DefaultMerge   MergeStrategy `json:"defaultMerge"`
	DefaultSources int           `json:"defaultSources"`
	AttemptBudget  time.Duration `json:"-"`
	Deadline       time.Duration `json:"-"`
	StragglerCap   time.Duration `json:"-"`
	AutoEligible   bool          `json:"autoEligible"`
	Description    string        `json:"description"`
	WhenToUse      string        `json:"whenToUse"`
}

var modeTable = []ModeSpec{
	{
		Mode:           ModeGeneral,
		Input:          InputQuery,
		DefaultMerge:   StrategyFused,
		DefaultSources: 3,
		AttemptBudget:  BudgetGeneralAttempt,
		Deadline:       BudgetGeneralDeadline,
		StragglerCap:   BudgetGeneralStraggler,
		AutoEligible:   true,
		Description:    "通用全网检索（并发多引擎 RRF 融合）",
		WhenToUse:      "常规事实核查、技术文档、产品资料等通用查询",
	},
	{
		Mode:           ModeNews,
		Input:          InputQuery,
		DefaultMerge:   StrategyFused,
		DefaultSources: 3,
		AttemptBudget:  BudgetNewsAttempt,
		Deadline:       BudgetNewsDeadline,
		StragglerCap:   BudgetNewsStraggler,
		AutoEligible:   true,
		Description:    "实时新闻与近期动态检索",
		WhenToUse:      "查询突发事件、版本发布动态与近期行业新闻",
	},
	{
		Mode:           ModeAcademic,
		Input:          InputQuery,
		DefaultMerge:   StrategyFused,
		DefaultSources: 3,
		AttemptBudget:  BudgetAcademicAttempt,
		Deadline:       BudgetAcademicDeadline,
		StragglerCap:   BudgetAcademicStraggler,
		AutoEligible:   true,
		Description:    "学术论文与研究文献检索",
		WhenToUse:      "查找 arXiv、DOI、预印本与技术研究论文",
	},
	{
		Mode:           ModeScholar,
		Input:          InputQuery,
		DefaultMerge:   StrategyChain,
		DefaultSources: 1,
		AttemptBudget:  BudgetScholarAttempt,
		Deadline:       BudgetScholarDeadline,
		StragglerCap:   0,
		AutoEligible:   true,
		Description:    "学术引用与 Google Scholar 题录检索",
		WhenToUse:      "精确查引文量、论文版本与 PDF 题录",
	},
	{
		Mode:           ModeCommunity,
		Input:          InputQuery,
		DefaultMerge:   StrategyFused,
		DefaultSources: 2,
		AttemptBudget:  BudgetCommunityAttempt,
		Deadline:       BudgetCommunityDeadline,
		StragglerCap:   BudgetCommunityStraggler,
		AutoEligible:   true,
		Description:    "社区问答、口碑与实践讨论检索（如知乎等）",
		WhenToUse:      "查阅真实用户评价、知乎问答与技术社区讨论",
	},
	{
		Mode:           ModeExtract,
		Input:          InputURL,
		DefaultMerge:   StrategyChain,
		DefaultSources: 1,
		AttemptBudget:  BudgetExtractAttempt,
		Deadline:       BudgetExtractDeadline,
		StragglerCap:   0,
		AutoEligible:   true,
		Description:    "单页网页正文提取（先免费本地直抓，再按插件链降级）",
		WhenToUse:      "已有明确 URL，需要干净正文文本或 Markdown",
	},
	{
		Mode:           ModeDeep,
		Input:          InputQuery,
		DefaultMerge:   StrategyFused,
		DefaultSources: 5,
		AttemptBudget:  BudgetDeepAttempt,
		Deadline:       BudgetDeepDeadline,
		StragglerCap:   BudgetDeepStraggler,
		AutoEligible:   false,
		Description:    "高召回深度宽覆盖检索（仅允许显式指定）",
		WhenToUse:      "需要跨更多引擎最大化召回率且不计较额外配额消耗时",
	},
}

// AllModes returns a copy of the authoritative concrete mode table.
func AllModes() []ModeSpec {
	out := make([]ModeSpec, len(modeTable))
	copy(out, modeTable)
	return out
}

// Lookup returns the authoritative ModeSpec for a concrete mode.
func Lookup(mode Mode) (ModeSpec, bool) {
	for _, spec := range modeTable {
		if spec.Mode == mode {
			return spec, true
		}
	}
	return ModeSpec{}, false
}

// ParseMode parses and validates a user-supplied mode name (including "auto").
func ParseMode(raw string) (Mode, error) {
	clean := Mode(strings.ToLower(strings.TrimSpace(raw)))
	if clean == "" || clean == ModeAuto {
		return ModeAuto, nil
	}
	if _, ok := Lookup(clean); ok {
		return clean, nil
	}
	return "", fmt.Errorf("未知搜索模式 %q（可选: auto | general | news | academic | scholar | community | extract | deep）", raw)
}

// ParseStrategy validates an explicit built-in dispatch strategy flag.
func ParseStrategy(raw string) (MergeStrategy, error) {
	clean := MergeStrategy(strings.ToLower(strings.TrimSpace(raw)))
	switch clean {
	case "", StrategyFused, StrategyChain, StrategyRace, StrategyRoundRobin, StrategySingle:
		return clean, nil
	default:
		return "", fmt.Errorf("未知内置调度算法 %q（可选: fused | chain | race | round-robin | single）", raw)
	}
}

// AutoDecision captures the deterministic routing verdict and human-readable reason.
type AutoDecision struct {
	RequestedMode Mode   `json:"requestedMode"`
	ResolvedMode  Mode   `json:"resolvedMode"`
	Reason        string `json:"reason"`
	FreshnessHint string `json:"freshnessHint,omitempty"`
}

var (
	scholarCueRe   = regexp.MustCompile(`(?i)\b(google\s+scholar|scholar\s+citations?|citation\s+count)\b|谷歌学术|引用次数`)
	academicCueRe  = regexp.MustCompile(`(?i)\b(arxiv|doi:|preprint|peer[- ]reviewed|research\s+paper|whitepaper|literature\s+review)\b|学术论文|预印本|论文综述`)
	communityCueRe = regexp.MustCompile(`(?i)\b(zhihu|reddit|hacker\s*news|subreddit)\b|知乎|评价怎么样|真实体验|避坑`)
	newsCueRe      = regexp.MustCompile(`(?i)\b(breaking\s+news|latest\s+news|today'?s\s+news|headlines)\b|最新新闻|今日要闻|热点新闻|刚刚发布`)
	freshDayRe     = regexp.MustCompile(`(?i)\b(today|yesterday|breaking)\b|今天|今日|昨天`)
	freshWeekRe    = regexp.MustCompile(`(?i)\b(this\s+week|past\s+week|latest)\b|本周|这周|近一周`)
	freshMonthRe   = regexp.MustCompile(`(?i)\b(this\s+month|past\s+month)\b|本月|近一月`)
	freshYearRe    = regexp.MustCompile(`(?i)\b(this\s+year|past\s+year)\b|今年|近一年`)
)

// Route determines the concrete mode cleanly as a pure function.
// Auto mode NEVER selects ModeDeep.
func Route(requested Mode, input string, explicitTimeRange string) AutoDecision {
	trimmed := strings.TrimSpace(input)
	if requested != "" && requested != ModeAuto {
		return AutoDecision{
			RequestedMode: requested,
			ResolvedMode:  requested,
			Reason:        "显式指定模式",
		}
	}
	if isAbsoluteHTTPURL(trimmed) {
		return AutoDecision{
			RequestedMode: ModeAuto,
			ResolvedMode:  ModeExtract,
			Reason:        "输入为独立 HTTP(S) URL，自动路由至正文提取模式",
		}
	}
	if scholarCueRe.MatchString(trimmed) {
		return AutoDecision{
			RequestedMode: ModeAuto,
			ResolvedMode:  ModeScholar,
			Reason:        "命中学术题录/引用关键词",
		}
	}
	if academicCueRe.MatchString(trimmed) {
		return AutoDecision{
			RequestedMode: ModeAuto,
			ResolvedMode:  ModeAcademic,
			Reason:        "命中论文/学术研究关键词",
		}
	}
	if communityCueRe.MatchString(trimmed) {
		return AutoDecision{
			RequestedMode: ModeAuto,
			ResolvedMode:  ModeCommunity,
			Reason:        "命中知乎/社区口碑讨论关键词",
		}
	}
	if newsCueRe.MatchString(trimmed) {
		hint := ""
		if strings.TrimSpace(explicitTimeRange) == "" {
			hint = inferFreshness(trimmed)
		}
		return AutoDecision{
			RequestedMode: ModeAuto,
			ResolvedMode:  ModeNews,
			Reason:        "命中新闻/实时动态关键词",
			FreshnessHint: hint,
		}
	}
	return AutoDecision{
		RequestedMode: ModeAuto,
		ResolvedMode:  ModeGeneral,
		Reason:        "默认通用全网检索",
	}
}

func isAbsoluteHTTPURL(s string) bool {
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func inferFreshness(q string) string {
	switch {
	case freshDayRe.MatchString(q):
		return "day"
	case freshWeekRe.MatchString(q):
		return "week"
	case freshMonthRe.MatchString(q):
		return "month"
	case freshYearRe.MatchString(q):
		return "year"
	default:
		return ""
	}
}
