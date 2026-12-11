package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	. "web-api/common"
	"web-api/dao"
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

func registerMatchManagement(router *gin.Engine, adminToken string, discover ...func(context.Context) (string, error)) {
	route := matchManagementPath + "/*operation"
	UrlPloys().SetPloy(route, []ACCOUNT_TYPE{M})
	lookup := func(ctx context.Context) (string, error) {
		redisDao := dao.RedisIns()
		if redisDao == nil || redisDao.Client == nil {
			return "", fmt.Errorf("redis unavailable")
		}
		return discoverMatchEndpoint(ctx, redisDao.Client)
	}
	if len(discover) > 0 {
		lookup = discover[0]
	}
	for method := range matchManagementOperations {
		router.Handle(method, route, CheckPermissions(), func(c *gin.Context) { matchManagement(c, adminToken, lookup) })
	}
}

type matchEndpoint struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
	Port int    `json:"port"`
}

func discoverMatchEndpoint(ctx context.Context, redis redis.UniversalClient) (string, error) {
	if redis == nil {
		return "", fmt.Errorf("match registry unavailable")
	}
	var cursor uint64
	var endpoints []matchEndpoint
	for {
		keys, next, err := redis.Scan(ctx, cursor, "/grpc/registry/go-match/go-match-*", 100).Result()
		if err != nil {
			return "", err
		}
		for _, key := range keys {
			raw, err := redis.Get(ctx, key).Result()
			if err != nil {
				continue
			}
			var endpoint matchEndpoint
			if json.Unmarshal([]byte(raw), &endpoint) != nil || endpoint.Name != "go-match" || endpoint.Addr == "" || endpoint.Port < 1 || endpoint.Port > 65535 {
				continue
			}
			endpoints = append(endpoints, endpoint)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	if len(endpoints) == 0 {
		return "", fmt.Errorf("match service is not registered")
	}
	endpoint := endpoints[time.Now().UnixNano()%int64(len(endpoints))]
	return "http://" + net.JoinHostPort(endpoint.Addr, strconv.Itoa(endpoint.Port)), nil
}

func matchManagement(c *gin.Context, adminToken string, lookup func(context.Context) (string, error)) {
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

	base, err := lookup(c.Request.Context())
	if err != nil || adminToken == "" {
		fail(http.StatusServiceUnavailable, "比赛管理服务未配置")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, matchManagementLimit))
	if err != nil {
		fail(http.StatusBadRequest, "无法读取比赛配置")
		return
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, strings.TrimRight(base, "/")+"/internal/v1/management"+operation, bytes.NewReader(body))
	if err != nil {
		fail(http.StatusServiceUnavailable, "比赛管理服务地址无效")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", adminToken)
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
