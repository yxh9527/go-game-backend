package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	. "web-api/common"
)

const matchManagementPath = "/api/auth/v1/gogame-match"
const matchManagementLimit = 2 << 20

var matchManagementOperations = map[string]*regexp.Regexp{
	http.MethodGet:    regexp.MustCompile(`^/(matches(/[1-9][0-9]*(/runtime)?)?|schedules|tickets|ticket-rates|awards|blinds)$`),
	http.MethodPost:   regexp.MustCompile(`^/(matches(/[1-9][0-9]*/(terminate|archive))?|schedules|tickets(/[1-9][0-9]*/issue)?|awards|blinds)$`),
	http.MethodPut:    regexp.MustCompile(`^/(matches/[1-9][0-9]*(/(state|pause))?|schedules/[1-9][0-9]*|tickets/[1-9][0-9]*|ticket-rates|awards/[1-9][0-9]*|blinds/[1-9][0-9]*)$`),
	http.MethodDelete: regexp.MustCompile(`^/(matches|tickets|blinds)/[1-9][0-9]*$`),
}

var matchManagementClient = &http.Client{
	Timeout:       25 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

func registerMatchManagement(router *gin.Engine) {
	route := matchManagementPath + "/*operation"
	UrlPloys().SetPloy(route, []ACCOUNT_TYPE{M})
	for method := range matchManagementOperations {
		router.Handle(method, route, CheckPermissions(), matchManagement)
	}
}

func matchManagement(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	fail := func(status int, message string) { c.JSON(status, gin.H{"code": status, "msg": message}) }
	operation := c.Param("operation")
	pattern := matchManagementOperations[c.Request.Method]
	if pattern == nil || !pattern.MatchString(operation) {
		fail(http.StatusNotFound, "比赛管理操作不存在")
		return
	}
	agent := c.GetHeader("X-Agent-Id")
	if agent != "" {
		id, err := strconv.ParseInt(agent, 10, 53)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != agent {
			fail(http.StatusBadRequest, "代理 ID 必须为正整数")
			return
		}
	}
	if agent == "" && (operation == "/matches" || strings.HasPrefix(operation, "/matches/") ||
		operation == "/schedules" || strings.HasPrefix(operation, "/schedules/")) {
		fail(http.StatusBadRequest, "请选择代理")
		return
	}

	target, err := url.Parse(os.Getenv("GOGAME_MATCH_INTERNAL_URL"))
	token := os.Getenv("GOGAME_ADMIN_TOKEN")
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") ||
		target.User != nil || target.RawQuery != "" || target.Fragment != "" || token == "" {
		fail(http.StatusServiceUnavailable, "比赛管理服务未配置")
		return
	}
	target.Path = strings.TrimRight(target.Path, "/") + "/internal/v1/management" + operation
	target.RawPath = ""
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, matchManagementLimit))
	if err != nil {
		fail(http.StatusBadRequest, "无法读取比赛配置")
		return
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		fail(http.StatusServiceUnavailable, "比赛管理服务地址无效")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", token)
	if agent != "" {
		req.Header.Set("X-Agent-Id", agent)
	}
	reply, err := matchManagementClient.Do(req)
	if err != nil {
		fail(http.StatusBadGateway, "比赛服务未响应，请刷新确认操作结果")
		return
	}
	defer reply.Body.Close()
	result, err := io.ReadAll(io.LimitReader(reply.Body, matchManagementLimit+1))
	if err != nil || len(result) > matchManagementLimit || !strings.HasPrefix(reply.Header.Get("Content-Type"), "application/json") {
		fail(http.StatusBadGateway, "比赛服务返回无效")
		return
	}
	c.Data(reply.StatusCode, "application/json; charset=utf-8", result)
}
