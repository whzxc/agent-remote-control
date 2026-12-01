export const decorativeSvg = (svg: string) => svg.replace(/<title\b[^>]*>[\s\S]*?<\/title>/gi, '');
