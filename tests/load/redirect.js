// Redirect load test: a constant arrival rate of GET /{code} against one node.
// setup() registers a throwaway account and creates the link, unless CODE names one.
import http from 'k6/http'
import { check, fail } from 'k6'

const baseURL = (__ENV.BASE_URL || 'http://localhost:8080').replace(/\/$/, '')
const rate = Number(__ENV.RATE || 5000)
const duration = __ENV.DURATION || '30s'

export const options = {
  discardResponseBodies: true,
  scenarios: {
    redirect: {
      executor: 'constant-arrival-rate',
      rate,
      timeUnit: '1s',
      duration,
      preAllocatedVUs: 200,
      maxVUs: 2000,
    },
  },
  // Only redirect requests count: setup() requests carry no redirect tag.
  thresholds: {
    'http_req_duration{name:redirect}': ['p(99)<5'],
    'checks{name:redirect}': ['rate>0.999'],
    dropped_iterations: ['count==0'],
  },
  summaryTrendStats: ['avg', 'min', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
}

function post(path, body, token) {
  const headers = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  return http.post(`${baseURL}${path}`, JSON.stringify(body), { headers, responseType: 'text' })
}

export function setup() {
  if (__ENV.CODE) return { code: __ENV.CODE }

  const suffix = `${Date.now()}-${Math.floor(Math.random() * 1e6)}`
  const credentials = { email: `load-${suffix}@example.com`, password: 'load-test-password' }
  const registered = post('/api/v1/auth/register', credentials)
  if (registered.status !== 201) fail(`register: ${registered.status} ${registered.body}`)
  const login = post('/api/v1/auth/login', credentials)
  if (login.status !== 200) fail(`login: ${login.status} ${login.body}`)

  const created = post('/api/v1/links', { target: 'https://go.dev/', alias: `load-${suffix}` }, login.json('access_token'))
  if (created.status !== 201) fail(`create link: ${created.status} ${created.body}`)
  return { code: created.json('code') }
}

export default function (data) {
  const response = http.get(`${baseURL}/${encodeURIComponent(data.code)}`, {
    redirects: 0,
    tags: { name: 'redirect' },
  })
  check(response, { 'redirect is 302': (r) => r.status === 302 }, { name: 'redirect' })
}
