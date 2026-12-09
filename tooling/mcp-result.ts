export function toolResult<T = unknown>(response: unknown) {
  const content = response && typeof response === 'object' && 'content' in response ? response.content : undefined;
  const block: unknown = Array.isArray(content)
    ? content.find((item: unknown) => item && typeof item === 'object' && 'type' in item && item.type === 'text')
    : undefined;
  const text = block && typeof block === 'object' && 'text' in block ? block.text : undefined;
  if (typeof text !== 'string') throw new Error('Invalid ARC tool result: expected JSON text content');
  return JSON.parse(text) as T;
}
