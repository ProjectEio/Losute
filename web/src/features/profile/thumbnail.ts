// Only a small square JPEG crosses the local API. The Go service decodes
// and normalizes it again before saving it or sharing it with peers.
export async function thumbnail(file: File) {
  if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type) || file.size > 8 * 1024 * 1024)
    throw Error('支持 PNG / JPEG / WebP（≤ 8 MB）')
  const img = await createImageBitmap(file, { resizeQuality: 'high' })
  try {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 128
    const ctx = canvas.getContext('2d')!
    const side = Math.min(img.width, img.height)
    ctx.fillStyle = 'white'
    ctx.fillRect(0, 0, 128, 128)
    ctx.drawImage(img, (img.width - side) / 2, (img.height - side) / 2, side, side, 0, 0, 128, 128)
    return canvas.toDataURL('image/jpeg', 0.9)
  } finally {
    img.close()
  }
}
