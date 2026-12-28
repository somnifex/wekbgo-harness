import type { KnowledgeProcessOverrides as Overrides } from '@/types/knowledgeProcess'

const engineOptions = new Set([
  'pdf_force_scanned', 'xlsx_first_row_as_header', 'xlsx_percent_as_text',
  'mineru_enable_formula', 'mineru_enable_table', 'mineru_enable_ocr', 'mineru_parse_method', 'mineru_language',
  'mineru_cloud_enable_formula', 'mineru_cloud_enable_table', 'mineru_cloud_enable_ocr', 'mineru_cloud_language',
  'odl_markdown_with_html', 'paddleocr_vl_use_seal_recognition', 'paddleocr_vl_use_chart_recognition',
  'paddleocr_vl_cloud_use_seal_recognition', 'paddleocr_vl_cloud_use_chart_recognition',
])

// These are JSON API values, possibly wrapped in Vue reactive proxies.
export const cloneConfig = <T>(value: T): T => value == null ? value : JSON.parse(JSON.stringify(value))
const equal = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
type Fields = Record<string, unknown>
function object(value: unknown): Fields {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Fields : {}
}

function applyChanges(result: Fields, defaults: Fields, before: Fields, after: Fields) {
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
    const value = after[key]
    if (equal(before[key], value)) continue
    if (typeof value === 'object' && value && !Array.isArray(value)) {
      const section = object(result[key])
      applyChanges(section, object(defaults[key]), object(before[key]), object(value))
      if (Object.keys(section).length) result[key] = section
      else delete result[key]
    } else if (value === undefined || equal(value, defaults[key])) {
      delete result[key]
    } else {
      result[key] = value
    }
  }
}

/** Omission reuses the last snapshot. An empty object explicitly restores inheritance. */
export function editedOverrides(original: Overrides | undefined, defaults: Overrides, opened: Overrides, current: Overrides, reset = false): Overrides | undefined {
  const after = cloneConfig(current)
  if (!reset && equal(opened, after)) return undefined
  const result = cloneConfig(reset ? {} : original ?? {}) as Overrides
  applyChanges(object(result), object(defaults), object(opened), object(after))

  // A pipeline owns its parameter schema. Never mix parameters between pipelines.
  const pipeline = (o: Overrides) => [o.image_pipeline, o.image_pipeline_params]
  if (!equal(pipeline(opened), pipeline(after))) {
    delete result.image_pipeline
    delete result.image_pipeline_params
    if (after.image_pipeline && !equal(pipeline(after), pipeline(defaults))) {
      result.image_pipeline = after.image_pipeline
      if (after.image_pipeline_params) result.image_pipeline_params = after.image_pipeline_params
    }
  }
  if (!equal(opened.parser_engine_rules, after.parser_engine_rules) && result.chunking_config) {
    delete result.chunking_config.parser_engine_rules
    if (!Object.keys(result.chunking_config).length) delete result.chunking_config
  }
  const options = result.parser_engine_overrides
  if (options) {
    for (const key of Object.keys(options)) if (!engineOptions.has(key)) delete options[key]
    if (!Object.keys(options).length) delete result.parser_engine_overrides
  }
  return result
}
