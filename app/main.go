// Adapted from Microsoft MSAL Go v1.10.1 apps/public/example_test.go.
// Copyright (c) Microsoft Corporation. Licensed under MIT; see LICENSE-MSAL.txt.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

var clientID = regexp.MustCompile("(?i)^[a-f0-9]{8}-([a-f0-9]{4}-){3}[a-f0-9]{12}$")

func login(ctx context.Context, id string) (public.AuthResult, error) {
	return loginAt(ctx, id, os.Getenv("MAILDESK_TENANT"))
}

func loginAt(ctx context.Context, id, tenant string) (public.AuthResult, error) {
	client, err := newMailClient(id, tenant)
	if err != nil {
		return public.AuthResult{}, err
	}
	fmt.Println("请在微软登录窗口选择刚才指定的发件账号。")
	return interactive(ctx, client)
}

func newMailClient(id, tenant string, options ...public.Option) (public.Client, error) {
	if !clientID.MatchString(id) {
		return public.Client{}, errors.New("请先设置 MAILDESK_CLIENT_ID，填写你注册的桌面应用 ID")
	}
	tenant, err := directory(tenant)
	if err != nil {
		return public.Client{}, err
	}
	client, err := public.New(id, append(options, public.WithAuthority("https://login.microsoftonline.com/"+tenant))...)
	if err != nil {
		return public.Client{}, errors.New("MSAL 初始化失败")
	}
	return client, nil
}

func interactive(ctx context.Context, client public.Client, opts ...public.AcquireInteractiveOption) (public.AuthResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	// Microsoft Graph is the default OAuth resource for an unqualified scope.
	result, err := client.AcquireTokenInteractive(ctx, []string{"Mail.Send"}, opts...)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return public.AuthResult{}, signInError(err)
	}
	return result, nil
}

// No silent selection of a cached account. A login name is only a selection check;
// Graph /me always determines the actual mailbox.
func compose(ctx context.Context, r report, in io.Reader, out io.Writer, auth func(context.Context, string) (public.AuthResult, error), transport http.RoundTripper) error {
	if len(r.Addresses) == 0 {
		return errors.New("没有有效发件地址")
	}
	sc := bufio.NewScanner(in)
	ask := func(prompt string) string {
		fmt.Fprint(out, prompt)
		if !sc.Scan() {
			return ""
		}
		return strings.TrimSpace(sc.Text())
	}
	for i, s := range r.Addresses[:min(10, len(r.Addresses))] {
		fmt.Fprintf(out, "%d. %s\n", i+1, s)
	}
	choice := ask("输入发件账号序号或完整地址（只显示前 10 个）：")
	var from string
	if n, err := strconv.Atoi(choice); err == nil && n > 0 && n <= len(r.Addresses) {
		from = r.Addresses[n-1]
	} else {
		for _, s := range r.Addresses {
			if strings.EqualFold(choice, s) {
				from = s
				break
			}
		}
	}
	if from == "" {
		return errors.New("未选中有效账号")
	}
	to := ask("单个收件地址：")
	if !address(to) {
		return errors.New("收件地址格式错误")
	}
	sub := ask("邮件主题：")
	if sub == "" || len(sub) > 512 {
		return errors.New("主题应为 1 到 512 字节")
	}
	fmt.Fprintln(out, "输入纯文本正文，单独一行 . 结束：")
	var b strings.Builder
	for {
		if !sc.Scan() {
			return errors.New("未完成正文输入")
		}
		if sc.Text() == "." {
			break
		}
		b.WriteString(sc.Text())
		b.WriteByte('\n')
		if b.Len() > 65536 {
			return errors.New("正文超过 64 KiB")
		}
	}
	body := strings.TrimSpace(b.String())
	if body == "" {
		return errors.New("正文为空")
	}
	fmt.Fprintf(out, "\n发件登录名：%s\n收件人：%s\n主题：%s\n%s\n", from, to, sub, body)
	if ask("输入 LOGIN 继续登录，其他输入取消：") != "LOGIN" {
		fmt.Fprintln(out, "已取消")
		return nil
	}
	result, err := auth(ctx, os.Getenv("MAILDESK_CLIENT_ID"))
	if err != nil {
		return err
	}
	if err := verifyIdentity(result, from); err != nil {
		return err
	}
	fmt.Fprintf(out, "登录账号：%s → %s\n", from, to)
	if ask("输入 SEND 确认提交这一封邮件：") != "SEND" {
		fmt.Fprintln(out, "已取消")
		return nil
	}
	if err := submit(ctx, transport, result.AccessToken, to, sub, body); err != nil {
		return err
	}
	fmt.Fprintln(out, "202 Accepted：Graph 已接受请求，不代表已送达。")
	return nil
}

func run(args []string) error {
	if len(args) == 0 || len(args) == 1 && args[0] == "web" {
		return serve()
	}
	if len(args) != 2 || (args[0] != "check" && args[0] != "compose") {
		return errors.New("用法：maildesk.exe check 地址.txt 或 maildesk.exe compose 地址.txt")
	}
	r, err := load(args[1])
	if err != nil {
		return err
	}
	fmt.Println(r.summary())
	if args[0] == "check" {
		return nil
	}
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return errors.New("请在交互终端中编写邮件")
	}
	return compose(context.Background(), r, os.Stdin, os.Stdout, login, nil)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
