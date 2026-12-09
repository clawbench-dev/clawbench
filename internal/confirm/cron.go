package confirm

import (
	"strconv"
	"strings"
)

// HumanizeCron 把常见的 5 段式 cron 翻成中文人话，认不出就返回空串。
//
// 只为确认弹窗服务：让用户一眼看出「每天 18:00」而不是「0 18 * * *」。
// 刻意只认最常见的几种形状，认不出就退回原样展示 cron，绝不猜错。
func HumanizeCron(expr string) string {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return ""
	}
	minute, hour, dom, month, dow := fields[0], fields[1], fields[2], fields[3], fields[4]
	if month != "*" || !isDigits(minute) || !isDigits(hour) {
		return ""
	}
	clock := pad2(hour) + ":" + pad2(minute)
	switch {
	case dom == "*" && dow == "*":
		return "每天 " + clock
	case dom == "*" && isWeekday(dow):
		return "每周" + weekdayName(dow) + " " + clock
	case isDigits(dom) && dow == "*":
		return "每月 " + strconv.Itoa(atoi(dom)) + " 日 " + clock
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func pad2(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// isWeekday 只认单个数字 0-6（cron 的星期：0 与 7 都是周日）。
func isWeekday(s string) bool {
	return len(s) == 1 && s[0] >= '0' && s[0] <= '6'
}

func weekdayName(s string) string {
	switch s {
	case "1":
		return "一"
	case "2":
		return "二"
	case "3":
		return "三"
	case "4":
		return "四"
	case "5":
		return "五"
	case "6":
		return "六"
	default:
		return "日"
	}
}
