import{Et as e,Ft as t,Ht as n,It as r,L as i,Lt as a,M as o,N as s,Pt as c,Rt as l,Vt as u,X as d,Xt as f,Yt as ee,Zt as te,fn as p,gt as m,hn as h,in as g,mt as ne,pt as re,r as _,un as v,ut as ie,vt as ae,zt as y}from"./index-ZbGb5AhP.js";import{t as oe}from"./circle-check-DTME9TXc.js";var se=e({name:`activity`,size:24,node:[[`path`,{d:`M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2`,key:`169zse`}]]}),ce=e({name:`rotate-cw`,size:24,node:[[`path`,{d:`M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8`,key:`1p45f6`}],[`path`,{d:`M21 3v5h-5`,key:`1q7to0`}]]}),le=e({name:`terminal`,size:24,node:[[`path`,{d:`M12 19h8`,key:`baeox8`}],[`path`,{d:`m4 17 6-6-6-6`,key:`1yngyt`}]]}),ue={class:`extapi-wrap`,"aria-label":`外部 REST API 管理`},de={class:`panel settings-card`},et={class:`setting-row`},b=[`aria-checked`,`disabled`],x={class:`setting-row`},S=[`aria-checked`,`disabled`],C={class:`extapi-fields`},w={class:`extapi-field`},T={class:`extapi-copy-box`},E={key:0,class:`extapi-field`},D={class:`extapi-copy-box`},O={class:`extapi-key-text`},k={class:`row`},A=[`aria-label`,`title`],j=[`disabled`],M={class:`extapi-actions`},N=[`disabled`],P={class:`muted`},F={key:0,class:`notice extapi-test-ok`,role:`status`},I={key:1,class:`error`,role:`alert`},L={class:`panel settings-card`},R={class:`extapi-code-bar`},tt={class:`choices`},z=[`aria-pressed`],B=[`aria-pressed`],nt={class:`extapi-code`},rt={class:`panel settings-card`},it={class:`extapi-table-wrap`},at={class:`extapi-table`},ot={class:`extapi-method`},V=_({__name:`ExternalAPI`,setup(e){let _=v({enabled:!0,requireKey:!1,hasKey:!1,key:``,updated:``,baseUrl:`http://127.0.0.1:23180/v1`}),V=v(!0),H=v(!1),U=v(!1),W=v(!1),G=v(`python`),K=v(null),q=v(``),J=v(!1),st=t(()=>_.value.key?U.value?_.value.key:_.value.key.slice(0,10)+`••••••••••••••••••••••••••••`+_.value.key.slice(-6):`尚未生成（开启密钥鉴权后自动生成）`),Y=t(()=>U.value&&_.value.key?_.value.key:`<YOUR_API_KEY>`),X=t(()=>{let e=_.value.baseUrl,t=_.value.requireKey?` -H "Authorization: Bearer ${Y.value}"`:``;return`# 1. 健康检查
curl${t} "${e}/health"

# 2. 实时拉取指定 163/Outlook 账号最新邮件并自动提取验证码
curl${t} \\
  "${e}/inbox/latest?email=yourname@163.com&folder=inbox&refresh=1"

# 3. 批量并发同步收件箱
curl -X POST${t} -H "Content-Type: application/json" \\
  -d '{"all": true, "folder": "inbox", "limit": 15, "concurrency": 6, "async": true}' \\
  "${e}/inbox/sync"

# 4. 调用已连接账号发送邮件
curl -X POST${t} -H "Content-Type: application/json" \\
  -d '{"sender":"yourname@163.com","recipient":"user@qq.com","subject":"通知","body":"您好，这是一封测试邮件。","format":"Text"}' \\
  "${e}/send"`}),Z=t(()=>`import requests

BASE = "${_.value.baseUrl}"
${_.value.requireKey?`HEADERS = {"Authorization": "Bearer ${Y.value}"}
`:`HEADERS = {}
`}
# 1. 实时刷新并获取 163/Outlook 邮箱最新验证码
r = requests.get(
    f"{BASE}/inbox/latest",
    headers=HEADERS,
    params={"email": "yourname@163.com", "folder": "inbox", "refresh": "1"},
    timeout=30,
).json()
if r["ok"] and r["data"]["found"]:
    print("验证码:", r["data"]["extractedCode"])
    print("主题:", r["data"]["message"]["subject"])

# 2. 同步指定账号（或 all=True 并发同步全部账号）
sync_res = requests.post(
    f"{BASE}/inbox/sync",
    headers=HEADERS,
    json={"email": "yourname@163.com", "folder": "inbox", "limit": 20},
    timeout=30,
).json()
print("同步结果:", sync_res)

# 3. 发送单封邮件
send_res = requests.post(
    f"{BASE}/send",
    headers=HEADERS,
    json={
        "sender": "yourname@163.com",
        "recipient": "user@qq.com",
        "subject": "验证码通知",
        "body": "您的验证码是 123456，5 分钟内有效。",
        "format": "Text",
    },
    timeout=30,
).json()
print("发送结果:", send_res)`),ct=[[`GET`,`/v1/health`,`服务状态、版本号、已连接账号数与缓存邮件数`],[`GET`,`/v1/accounts`,`分页查询邮箱账号及最近收信同步状态（不含密钥）`],[`POST`,`/v1/inbox/sync`,`同步单个账号或高并发批量同步全部账号收件箱`],[`GET`,`/v1/inbox/sync/status`,`查询当前批量同步进度、成功/失败计数与错误明细`],[`POST`,`/v1/inbox/sync/cancel`,`停止进行中的收信箱批量同步任务`],[`GET`,`/v1/inbox/messages`,`搜索/分页读取已同步邮件（支持按 account_id / email / query 过滤）`],[`GET`,`/v1/inbox/message`,`读取单封邮件完整正文（纯文本 + HTML + 自动提取验证码）`],[`GET`,`/v1/inbox/latest`,`一站式查询最新邮件并提取验证码（refresh=1 时实时同步）`],[`POST`,`/v1/send`,`使用指定已连接账号发送纯文本/HTML 邮件并记录发送日志`],[`GET`,`/v1/customers`,`分页查询客户管理名单`],[`GET`,`/v1/templates`,`分页查询已保存的邮件模板`],[`GET / POST`,`/v1/tasks`,`查询发送任务列表或创建新的高并发批量发送任务（并发 1–100）`],[`POST`,`/v1/tasks/{id}/start|pause|resume|cancel`,`启动、暂停、继续或取消指定发送任务`]];async function Q(e){H.value=!0,K.value=null,q.value=``;try{_.value=await s(`externalAPISave`,{ExternalAPI:{Enabled:e.enabled,RequireKey:e.requireKey}}),i(`外部 API 配置已更新`)}catch(e){i(e.message,`error`)}finally{H.value=!1}}async function lt(){W.value=!1,H.value=!0,K.value=null,q.value=``;try{_.value=await s(`externalAPIRotate`),U.value=!0,i(`已生成新的 API Key，旧密钥立即失效`)}catch(e){i(e.message,`error`)}finally{H.value=!1}}async function $(e,t){if(e)try{await navigator.clipboard.writeText(e),i(`已复制${t}`)}catch{i(`复制失败，请手动选中复制`,`error`)}}async function ut(){J.value=!0,K.value=null,q.value=``;try{let e=_.value.requireKey&&_.value.key?{Authorization:`Bearer ${_.value.key}`}:{},t=await fetch(`/v1/health`,{method:`GET`,headers:e}),n=await t.json();!t.ok||!n.ok?q.value=n.error||`HTTP ${t.status}`:K.value=n.data}catch(e){q.value=e.message||`请求失败`}finally{J.value=!1}}return ee(async function(){V.value=!0;try{_.value=await s(`externalAPIStatus`)}catch(e){i(e.message,`error`)}finally{V.value=!1}}),(e,t)=>(f(),y(c,null,[r(`section`,ue,[r(`div`,de,[r(`h2`,null,[n(p(ie)),t[11]||=u(` 外部 REST API 配置 `,-1)]),t[21]||=r(`p`,null,[u(` 本机第三方程序、Python 脚本或 AI 工具可直接通过固定地址调用收信箱、验证码提取、单封发信与批量任务接口。默认免 Key 本机直连，仅监听 `),r(`code`,null,`127.0.0.1`),u(` 且自动拦截跨站网页请求。 `)],-1),r(`div`,et,[t[13]||=r(`span`,null,[u(` 启用外部 REST API `),r(`small`,null,`仅监听本机回环地址 127.0.0.1，不对外网暴露。`)],-1),r(`button`,{class:`toggle`,role:`switch`,"aria-label":`启用外部 REST API`,"aria-checked":_.value.enabled,disabled:V.value||H.value,onClick:t[0]||=e=>Q({enabled:!_.value.enabled,requireKey:_.value.requireKey})},[...t[12]||=[r(`span`,null,null,-1)]],8,b)]),r(`div`,x,[t[15]||=r(`span`,null,[u(` 启用 API Key 鉴权（可选） `),r(`small`,null,`关闭时本机调用无需任何请求头；开启后需传 Authorization: Bearer <key> 或 X-API-Key。`)],-1),r(`button`,{class:`toggle`,role:`switch`,"aria-label":`启用 API Key 鉴权`,"aria-checked":_.value.requireKey,disabled:V.value||H.value,onClick:t[1]||=e=>Q({enabled:_.value.enabled,requireKey:!_.value.requireKey})},[...t[14]||=[r(`span`,null,null,-1)]],8,S)]),r(`div`,C,[r(`div`,w,[t[17]||=r(`span`,{class:`extapi-label`},`接口根地址（固定端口）`,-1),r(`div`,T,[r(`code`,null,h(_.value.baseUrl),1),r(`button`,{class:`btn`,onClick:t[2]||=e=>$(_.value.baseUrl,`接口根地址`)},[n(p(m)),t[16]||=u(` 复制地址 `,-1)])])]),_.value.requireKey?(f(),y(`div`,E,[t[19]||=r(`span`,{class:`extapi-label`},`API Key（请求头：Authorization: Bearer <key> 或 X-API-Key）`,-1),r(`div`,D,[r(`code`,O,h(st.value),1),r(`div`,k,[_.value.key?(f(),y(`button`,{key:0,class:`ico`,"aria-label":U.value?`隐藏 API Key`:`显示 API Key`,title:U.value?`隐藏密钥`:`显示完整密钥`,onClick:t[3]||=e=>U.value=!U.value},[U.value?(f(),a(p(ne),{key:0})):(f(),a(p(re),{key:1}))],8,A)):l(``,!0),_.value.key?(f(),y(`button`,{key:1,class:`btn`,onClick:t[4]||=e=>$(_.value.key,`API Key`)},[n(p(m)),t[18]||=u(` 复制密钥 `,-1)])):l(``,!0),r(`button`,{class:`btn`,disabled:H.value,onClick:t[5]||=e=>W.value=!0},[n(p(ce)),u(` `+h(_.value.hasKey?`轮换密钥`:`生成密钥`),1)],8,j)])])])):l(``,!0)]),r(`div`,M,[r(`button`,{class:`btn primary`,disabled:!_.value.enabled||_.value.requireKey&&!_.value.key||J.value,onClick:ut},[n(p(se)),u(` `+h(J.value?`测试中…`:`测试 API 连通性`),1)],8,N),r(`span`,P,[n(p(d)),u(` `+h(_.value.requireKey?`已开启密钥鉴权`:`当前为免 Key 本机直连模式`)+` · 不返回任何账号密码或 OAuth 令牌。 `,1)])]),K.value?(f(),y(`div`,F,[n(p(oe)),r(`div`,null,[t[20]||=r(`strong`,null,`连接正常`,-1),u(` · `+h(K.value.service)+` `+h(K.value.version)+` · 共 `+h(K.value.accounts)+` 个邮箱（已连接 `+h(K.value.connectedAccounts)+` 个）· 已缓存 `+h(K.value.cachedMessages)+` 封邮件 `,1)])])):l(``,!0),q.value?(f(),y(`p`,I,[n(p(ae)),u(` `+h(q.value),1)])):l(``,!0)]),r(`div`,L,[r(`h2`,null,[n(p(le)),t[22]||=u(` 快速接入示例 `,-1)]),r(`div`,R,[r(`div`,tt,[r(`button`,{"aria-pressed":G.value===`python`,onClick:t[6]||=e=>G.value=`python`},`Python (requests)`,8,z),r(`button`,{"aria-pressed":G.value===`curl`,onClick:t[7]||=e=>G.value=`curl`},`cURL`,8,B)]),r(`button`,{class:`btn`,onClick:t[8]||=e=>$(G.value===`python`?Z.value:X.value,`示例代码`)},[n(p(m)),t[23]||=u(` 复制代码 `,-1)])]),r(`pre`,nt,[r(`code`,null,h(G.value===`python`?Z.value:X.value),1)])]),r(`div`,rt,[t[25]||=r(`h2`,null,`接口列表（全部返回 JSON：{"ok": true, "data": ...}）`,-1),r(`div`,it,[r(`table`,at,[t[24]||=r(`thead`,null,[r(`tr`,null,[r(`th`,null,`方法`),r(`th`,null,`路径`),r(`th`,null,`说明`)])],-1),r(`tbody`,null,[(f(),y(c,null,te(ct,([e,t,n])=>r(`tr`,{key:t},[r(`td`,null,[r(`span`,ot,h(e),1)]),r(`td`,null,[r(`code`,null,h(t),1)]),r(`td`,null,h(n),1)])),64))])])])])]),W.value?(f(),a(o,{key:0,title:`重新生成 API Key？`,onClose:t[10]||=e=>W.value=!1},{foot:g(()=>[r(`button`,{class:`btn`,onClick:t[9]||=e=>W.value=!1},`取消`),r(`button`,{class:`btn danger`,onClick:lt},`确认重新生成`)]),default:g(()=>[t[26]||=r(`p`,null,`生成新密钥后，旧密钥会立即失效，正在使用旧密钥的外部脚本需要同步更新。`,-1)]),_:1})):l(``,!0)],64))}},[[`__scopeId`,`data-v-113284b5`]]);export{V as default};