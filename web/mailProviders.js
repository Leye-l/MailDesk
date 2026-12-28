// Provider filters describe mailbox domains, independently from customer groups.
export const mailProviders = [
  { value: 'qq', label: 'QQ 邮箱', domains: ['qq.com'] },
  { value: 'gmail', label: 'Gmail / 谷歌邮箱', domains: ['gmail.com', 'googlemail.com'] },
  {
    value: 'outlook',
    label: 'Outlook / Hotmail',
    domains: ['outlook.com', 'hotmail.com', 'live.com', 'msn.com'],
  },
  { value: '163', label: '网易 163', domains: ['163.com'] },
  { value: '126', label: '网易 126', domains: ['126.com'] },
  { value: 'yeah', label: '网易 Yeah', domains: ['yeah.net'] },
  { value: 'foxmail', label: 'Foxmail', domains: ['foxmail.com'] },
  { value: 'icloud', label: 'iCloud', domains: ['icloud.com', 'me.com', 'mac.com'] },
  { value: 'yahoo', label: 'Yahoo', domains: ['yahoo.com', 'yahoo.com.cn', 'yahoo.co.jp', 'yahoo.co.uk'] },
  { value: 'sina', label: '新浪邮箱', domains: ['sina.com', 'sina.cn'] },
  { value: 'sohu', label: '搜狐邮箱', domains: ['sohu.com'] },
  { value: 'aliyun', label: '阿里云邮箱', domains: ['aliyun.com'] },
  { value: '139', label: '139 邮箱', domains: ['139.com'] },
  { value: '189', label: '189 邮箱', domains: ['189.cn'] },
  { value: 'other', label: '其他 / 企业邮箱', domains: [] },
]

export const mailboxSuffixes = mailProviders.flatMap((provider) =>
  provider.domains.map((domain) => ({ domain, label: `${provider.label} · @${domain}` })),
)

export function providerLabel(value) {
  return mailProviders.find((provider) => provider.value === value)?.label || '其他 / 企业邮箱'
}
