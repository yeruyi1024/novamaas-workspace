import { useTranslation } from 'react-i18next'

export function useMediaUnits() {
  return getMediaUnits(useTranslation().t)
}

export function getMediaUnits(t: (key: string) => string) {
  return {
    image: t('Per image'),
    output_seconds: t('Per output second'),
    io_seconds: t('Per input and output second'),
    billed_seconds: t('Per billed second'),
    video_tokens: t('Per million video tokens'),
  }
}
