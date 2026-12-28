import {randomBytes} from 'node:crypto'
import {writeFileSync} from 'node:fs'

const vars = ['JWT_SECRET','SYSTEM_AES_KEY','DB_PASSWORD','REDIS_PASSWORD','E2E_PASSWORD']
const lines = vars.map(name => name + '=' + randomBytes(16).toString('hex'))
lines.push('DISABLE_REGISTRATION=false','NEO4J_ENABLE=false','STORAGE_TYPE=local')
writeFileSync(new URL('.env.e2e', import.meta.url), lines.join('\n') + '\n', {flag:'wx',mode:0o600})
