const guides = {
  qq: {
    label: 'QQ / Foxmail',
    url: 'https://mail.qq.com/',
    help: 'https://service.mail.qq.com/',
    steps: [
      '打开 QQ 邮箱官方网页版，在设置中找到 POP3/IMAP/SMTP 等客户端服务。',
      '按 QQ 要求开启 SMTP 并完成验证，生成专用授权码。',
      '回到 MailDesk 填写完整邮箱与授权码，验证并保存；不要填写 QQ 登录密码。',
    ],
  },
  gmail: {
    label: 'Google Gmail',
    url: 'https://myaccount.google.com/apppasswords',
    help: 'https://support.google.com/accounts/answer/185833?hl=zh-Hans',
    steps: [
      '在 Google 账号官方安全设置完成两步验证。',
      '账号允许时创建应用专用密码；组织策略或高级保护可能不提供此选项。',
      '回到 MailDesk 填写完整 Gmail 地址与应用专用密码，验证并保存。',
    ],
  },
  163: {
    label: '网易 163',
    url: 'https://mail.163.com/',
    help: 'https://help.mail.163.com/',
    steps: [
      '打开网易邮箱官方网页版的客户端 / POP3 / SMTP 设置。',
      '按服务商要求开启 SMTP、完成验证并获取授权码。',
      '回到 MailDesk 验证并保存，不填写网页登录密码。',
    ],
  },
  126: {
    label: '网易 126',
    url: 'https://mail.126.com/',
    help: 'https://help.mail.163.com/',
    steps: [
      '打开网易邮箱官方网页版的客户端 / POP3 / SMTP 设置。',
      '按服务商要求开启 SMTP、完成验证并获取授权码。',
      '回到 MailDesk 验证并保存，不填写网页登录密码。',
    ],
  },
  outlook: {
    label: '个人 Outlook / Hotmail',
    url: 'https://outlook.live.com/mail/0/options/mail/accounts',
    help: 'https://support.microsoft.com/office/pop-imap-and-smtp-settings-for-outlook-com-d088b986-291d-42b8-9564-9c414e2aa040',
    steps: [
      'MailDesk 的微软发信使用已授权的 Graph / Outlook 通道，不要求开启 SMTP。',
      '个人 Outlook / Hotmail 邮箱设置请使用 Outlook 官方网页，不能在 Microsoft 365 组织管理中心管理。',
      '若要另接支持 OAuth 的邮件客户端，请按 Outlook 官方说明完成授权，不填写普通密码或降级认证。',
    ],
  },
  microsoft: {
    label: 'Microsoft 365 组织邮箱',
    url: 'https://admin.microsoft.com/',
    help: 'https://learn.microsoft.com/exchange/clients-and-mobile-in-exchange-online/authenticated-client-smtp-submission',
    steps: [
      'MailDesk 的微软发信使用已授权的 Graph / Outlook 通道，不要求开启 SMTP。',
      '若组织另有 SMTP 集成需求，由管理员核对邮箱应用、组织策略和 OAuth SMTP 权限。',
      'SMTP 权限与 Graph Mail.Send 不同；不自动启用 Basic Auth，也不关闭组织安全默认值。',
    ],
  },
  custom: {
    label: '其他 / 企业邮箱',
    url: '',
    help: '',
    steps: [
      '向邮箱服务商核对官方 SMTP 主机、加密端口及账号授权要求。',
      '在服务商官方设置中完成客户端服务开通和授权。',
      '在 MailDesk 使用 SSL/TLS 或 STARTTLS 验证连接并保存。',
    ],
  },
}

export function smtpProviderForAddress(address) {
  const domain = String(address || '')
    .trim()
    .toLowerCase()
    .split('@')[1]
  if (['qq.com', 'foxmail.com'].includes(domain)) return 'qq'
  if (['gmail.com', 'googlemail.com'].includes(domain)) return 'gmail'
  if (domain === '163.com') return '163'
  if (domain === '126.com') return '126'
  if (['outlook.com', 'hotmail.com', 'live.com', 'msn.com'].includes(domain)) return 'microsoft'
  return 'custom'
}

export function smtpGuide(provider, address = '') {
  const selected = Object.hasOwn(guides, provider) ? provider : smtpProviderForAddress(address)
  if (selected === 'microsoft' && (!address || smtpProviderForAddress(address) === 'microsoft'))
    return guides.outlook
  return guides[selected] || guides.custom
}

export function smtpSetupStatus(info) {
  const states = {
    not_configured: '尚未配置 SMTP',
    configured: '配置已保存 · 尚未实时核对',
    ready: '本次 SMTP 连接与认证通过',
    provider_action_required: '需要完成服务商开通步骤',
    not_required: '当前微软通道无需 SMTP',
    check_failed: '本次 SMTP 检查未通过',
  }
  return states[info?.status] || '等待核对 SMTP 状态'
}
