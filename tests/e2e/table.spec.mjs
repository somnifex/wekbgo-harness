import { test, expect } from '@playwright/test'
import { channel, login, unique } from './client.mjs'

for (const name of ['exact', 'overflow', 'long']) {
  test('CSV 表摘要和列说明使用相同的完整样本行 · ' + name, async () => {
    test.setTimeout(90000)
    const api = await login()
    const source = await channel(api, 'table', 'table/v1')
    const { data: embedding } = await api('POST', '/models', {
      name: 'native', type: 'Embedding', channel_id: source.id,
      parameters: { embedding_parameters: { dimension: 768 } },
    }, 201)
    const { data: chat } = await api('POST', '/models', { name, type: 'KnowledgeQA', channel_id: source.id }, 201)
    const { data: kb } = await api('POST', '/knowledge-bases', {
      name: unique('sample'), embedding_model_id: embedding.id, summary_model_id: chat.id,
    }, 201)
    const path = '/knowledge-bases/' + kb.id
    try {
      const header = '水位记录'
      const prefix = '边界行"\\'
      const skeleton = 'Sample data (first 10 rows):\n' + JSON.stringify({ [header]: prefix }) + '\n'
      const size = name === 'long' ? 30000 : 24000 - [...skeleton].length + Number(name === 'overflow')
      const value = prefix + '潮'.repeat(size)
      const csv = header + '\n"' + value.replaceAll('"', '""') + '"\n末行标记\n'
      const file = new FormData()
      file.append('file', new File([csv], unique('tide') + '.csv', { type: 'text/csv' }))
      file.append('process_config', JSON.stringify({ summary_enabled: false }))
      const { data: doc } = await api('POST', path + '/knowledge/file', file)
      const query = '/chunks/' + doc.id + '?chunk_type=table_summary&chunk_type=table_column'
      const readTable = async () => {
        await expect.poll(async () => (await api('GET', '/knowledge/' + doc.id)).data.parse_status,
          { timeout: 45000 }).toBe('completed')
        const { data: chunks } = await api('GET', query)
        expect(chunks.map(row => row.chunk_type).sort()).toEqual(['table_column', 'table_summary'])
        for (const row of chunks) {
          expect(row.status).toBe(2)
          expect(row.content).toContain('样本符合预期')
        }
        return chunks.map(row => row.id)
      }
      const previous = await readTable()
      if (name === 'exact') {
        await api('POST', '/knowledge/' + doc.id + '/reparse', {})
        const current = await readTable()
        expect(new Set([...previous, ...current]).size).toBe(4)
      }
    } finally {
      await api('DELETE', path, undefined, [200, 202])
    }
  })
}
