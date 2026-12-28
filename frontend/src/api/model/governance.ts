import { get, put } from '../../utils/request'

export interface ModelPolicy {
  revision: number
  daily_tokens: number
  monthly_tokens: number
  daily_calls: number
  monthly_calls: number
  daily_cost: Record<string, number>
  monthly_cost: Record<string, number>
  fallbacks: Record<string, string[]>
  failure_threshold: number
  cooldown_seconds: number
}

interface Charge {
  model_id?: string
  model_name?: string
  currency: string
  tokens: number
  reserved_tokens: number
  cost: number
  reserved_cost: number
  audio_seconds: number
}

interface Usage extends Charge {
  calls: number
  estimated_calls: number
  unknown_calls: number
}

interface Attempt extends Charge {
  id: string
  status: 'pending' | 'settled' | 'estimated' | 'unknown' | 'cancelled'
  started_at: string
}
export interface UsageReport {
  start: string
  end: string
  totals: Usage[]
  models: Usage[]
  recent: Attempt[]
}

const root = '/api/v1/model-governance/'
export const getPolicy = async () => (await get<{ data: ModelPolicy }>(root + 'policy')).data
export const updatePolicy = async (draft: ModelPolicy) => (await put<{ data: ModelPolicy }>(root + 'policy', draft)).data
export const getUsage = async (start = '', end = '') => {
  const params = new URLSearchParams({ start, end, limit: '100' })
  return (await get<{ data: UsageReport }>(root + 'usage?' + params)).data
}
