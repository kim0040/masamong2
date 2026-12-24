// The guides on GitHub: a console in Korean opens the Korean page, every other language the English one. They are plain
// links: nothing about this installation goes along.
const pages = {
  home: ['Home', 'English'],
  start: ['빠른-시작', 'Quick-Start'],
  discord: ['Discord-연결', 'Connecting-Discord'],
} as const

export type GuidePage = keyof typeof pages

export const guide = (page: GuidePage, lang: string): string => `https://github.com/kim0040/masamong2/wiki/${encodeURIComponent(pages[page][lang === 'ko' ? 0 : 1])}`
