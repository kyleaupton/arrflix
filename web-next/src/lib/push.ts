import { notificationPreferencesSet, pushPublicKey, pushSubscribe } from '@/client/sdk.gen'

/**
 * Turns on push messages for this device and returns whether the user allowed
 * them. Call it from a tap: iOS refuses to ask otherwise.
 */
export async function enablePush(): Promise<boolean> {
  if ((await Notification.requestPermission()) !== 'granted') return false

  const { data: key } = await pushPublicKey<true>({ throwOnError: true })
  const registration = await navigator.serviceWorker.ready
  const subscription = await registration.pushManager.subscribe({
    userVisibleOnly: true,
    applicationServerKey: key.publicKey,
  })
  const { keys } = subscription.toJSON()
  await pushSubscribe<true>({
    throwOnError: true,
    body: {
      endpoint: subscription.endpoint,
      p256dh: keys?.p256dh ?? '',
      auth: keys?.auth ?? '',
    },
  })
  // The device is registered, but push stays off for the user until this is on.
  await notificationPreferencesSet<true>({
    throwOnError: true,
    body: { bundle: 'my_requests', target: 'push', enabled: true },
  })
  return true
}
