import { Fragment, useEffect, useRef, useState } from 'react'
import './App.css'

type Shipment = {
  id: string
  container_number: string
  bol_number: string
  mill: string
  price: string | number | null
  price_currency: string
  destination: string
  order_date: string | null
  eta: string | null
  status: 'ordered' | 'in_transit' | 'arrived_port' | 'delivered'
  fulfillment_type: 'client_pickup' | 'warehouse_storage'
  warehouse_name?: string | null
  notes: string
  gross_weight_kg: number | null
  cbm: number | null
  package_count: number
  purchased_count: number
  created_at?: string
  updated_at?: string
}

type ShipmentPackage = {
  id: string
  shipment_id: string
  pack_number: string | null
  product: string
  grade: string
  surface: string
  width_mm: number | null
  length_mm: number | null
  thickness_mm: number | null
  quantity: number
  volume_m3: number | null
  weight_kg: number | null
  customer_po_number: string | null
  purchased: boolean
  created_at: string
}

type PackageForm = {
  count: string
  pack_number: string
  product: string
  grade: string
  surface: string
  width_mm: string
  length_mm: string
  thickness_mm: string
  quantity: string
  volume_m3: string
  weight_kg: string
  customer_po_number: string
}

type ShipmentSortKey = 'container_number' | 'bol_number' | 'mill' | 'destination' | 'eta' | 'status' | 'price'
type SortDirection = 'asc' | 'desc'
type Theme = 'light' | 'dark'
type PackageLoadStatus = 'loading' | 'loaded' | 'error'
type ActiveView = 'shipments' | 'dashboard'

type ProductSummary = {
  mill: string
  product: string
  grade: string
  surface: string
  width_mm: number | null
  length_mm: number | null
  thickness_mm: number | null
  packageCount: number
  sheetCount: number
  statusCounts: Record<Shipment['status'], number>
}

const sortColumns: { key: ShipmentSortKey; label: string }[] = [
  { key: 'container_number', label: 'Container number' },
  { key: 'bol_number', label: 'BOL number' },
  { key: 'status', label: 'Status' },
  { key: 'mill', label: 'Mill' },
  { key: 'destination', label: 'Destination' },
  { key: 'eta', label: 'ETA' },
  { key: 'price', label: 'Price' },
]

const shipmentCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })
const shipmentStatuses: { key: Shipment['status']; label: string }[] = [
  { key: 'ordered', label: 'Ordered' },
  { key: 'in_transit', label: 'In transit' },
  { key: 'arrived_port', label: 'Arrived' },
  { key: 'delivered', label: 'Delivered' },
]

// The API's largest allowed page_size.
const shipmentPageSize = 200

// fetchAllShipments reads every page: sorting and the dashboard totals are
// worked out here, so a partial list would give wrong answers.
async function fetchAllShipments(signal: AbortSignal) {
  const shipmentsById = new Map<string, Shipment>()
  for (let page = 1; ; page += 1) {
    // Oldest first, so a container added while loading lands on the last page
    // instead of shifting the others.
    const response = await fetch(
      `/api/shipments/?sort=created_at&page_size=${shipmentPageSize}&page=${page}`,
      { signal },
    )
    if (!response.ok) {
      throw new Error(`Request failed (${response.status})`)
    }
    const data: { items: Shipment[]; total: number } = await response.json()
    for (const shipment of data.items) shipmentsById.set(shipment.id, shipment)
    if (data.items.length === 0 || page * shipmentPageSize >= data.total) {
      return [...shipmentsById.values()]
    }
  }
}

function compareShipments(
  left: Shipment,
  right: Shipment,
  key: ShipmentSortKey,
  direction: SortDirection,
) {
  const leftValue = left[key]
  const rightValue = right[key]
  if (leftValue == null) return rightValue == null ? 0 : 1
  if (rightValue == null) return -1
  let comparison: number
  if (key === 'price') {
    comparison = Number(leftValue) - Number(rightValue)
  } else if (typeof leftValue === 'number' && typeof rightValue === 'number') {
    comparison = leftValue - rightValue
  } else {
    comparison = shipmentCollator.compare(String(leftValue), String(rightValue))
  }
  return direction === 'asc' ? comparison : -comparison
}

type ShipmentForm = {
  container_number: string
  bol_number: string
  mill: string
  price: string
  price_currency: string
  destination: string
  order_date: string
  eta: string
  status: Shipment['status']
  fulfillment_type: Shipment['fulfillment_type']
  warehouse_name: string
  notes: string
  gross_weight_kg: string
  cbm: string
}

function App() {
  const [theme, setTheme] = useState<Theme>(() => {
    const savedTheme = localStorage.getItem('transitlog-theme')
    if (savedTheme === 'light' || savedTheme === 'dark') return savedTheme
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  })
  const [shipments, setShipments] = useState<Shipment[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [editingShipment, setEditingShipment] = useState<Shipment | null>(null)
  const [isCreating, setIsCreating] = useState(false)
  const [form, setForm] = useState<ShipmentForm | null>(null)
  const [saving, setSaving] = useState(false)
  const [deletingShipment, setDeletingShipment] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [editingPackage, setEditingPackage] = useState<ShipmentPackage | null>(null)
  const [packageForm, setPackageForm] = useState<PackageForm | null>(null)
  const [packageETag, setPackageETag] = useState('')
  const [packageStale, setPackageStale] = useState(false)
  const packageRequest = useRef<AbortController | null>(null)
  const [addingPackageTo, setAddingPackageTo] = useState<Shipment | null>(null)
  const [savingPackage, setSavingPackage] = useState(false)
  const [deletingPackage, setDeletingPackage] = useState(false)
  const [packageSaveError, setPackageSaveError] = useState('')
  const [expandedShipmentId, setExpandedShipmentId] = useState<string | null>(null)
  const [packagesByShipment, setPackagesByShipment] = useState<Record<string, ShipmentPackage[]>>({})
  const [packageLoadStatus, setPackageLoadStatus] = useState<Record<string, PackageLoadStatus>>({})
  const [packageErrors, setPackageErrors] = useState<Record<string, string>>({})
  const [packageReload, setPackageReload] = useState(0)
  const dashboardPackageRequests = useRef(new Set<string>())
  const [sortKey, setSortKey] = useState<ShipmentSortKey>('container_number')
  const [sortDirection, setSortDirection] = useState<SortDirection>('asc')
  const [activeView, setActiveView] = useState<ActiveView>('shipments')
  const [availableOnly, setAvailableOnly] = useState(false)
  const [expandedProductKey, setExpandedProductKey] = useState<string | null>(null)

  useEffect(() => {
    document.documentElement.dataset.theme = theme
    localStorage.setItem('transitlog-theme', theme)
  }, [theme])

  const sortedShipments = [...shipments].sort((left, right) => (
    compareShipments(left, right, sortKey, sortDirection)
  ))

  useEffect(() => {
    const controller = new AbortController()

    async function loadShipments() {
      try {
        setShipments(await fetchAllShipments(controller.signal))
      } catch (err) {
        if (!controller.signal.aborted) {
          setError(err instanceof Error ? err.message : 'Unable to load shipments')
        }
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false)
        }
      }
    }

    void loadShipments()
    return () => controller.abort()
  }, [])

  useEffect(() => {
    if (!expandedShipmentId || packagesByShipment[expandedShipmentId]) return

    const controller = new AbortController()
    const shipmentId = expandedShipmentId

    async function loadPackages() {
      try {
        const response = await fetch(`/api/shipments/${shipmentId}/packages`, {
          signal: controller.signal,
        })
        if (!response.ok) {
          throw new Error(`Request failed (${response.status})`)
        }
        const packages: ShipmentPackage[] = await response.json()
        setPackagesByShipment((current) => ({ ...current, [shipmentId]: packages }))
        setPackageLoadStatus((current) => ({ ...current, [shipmentId]: 'loaded' }))
      } catch (err) {
        if (!controller.signal.aborted) {
          setPackageErrors((current) => ({
            ...current,
            [shipmentId]: err instanceof Error ? err.message : 'Unable to load packages',
          }))
          setPackageLoadStatus((current) => ({ ...current, [shipmentId]: 'error' }))
        }
      }
    }

    void loadPackages()
    return () => controller.abort()
  }, [expandedShipmentId, packageReload, packagesByShipment])

  useEffect(() => {
    if (activeView !== 'dashboard') return

    const shipmentsToLoad = shipments.filter((shipment) => (
      !packagesByShipment[shipment.id]
      && packageLoadStatus[shipment.id] == null
      && !dashboardPackageRequests.current.has(shipment.id)
    ))
    if (shipmentsToLoad.length === 0) return

    shipmentsToLoad.forEach((shipment) => {
      dashboardPackageRequests.current.add(shipment.id)
      void fetch(`/api/shipments/${shipment.id}/packages`)
        .then(async (response) => {
          if (!response.ok) throw new Error(`Request failed (${response.status})`)
          const packages: ShipmentPackage[] = await response.json()
          setPackagesByShipment((current) => ({ ...current, [shipment.id]: packages }))
          setPackageLoadStatus((current) => ({ ...current, [shipment.id]: 'loaded' }))
        })
        .catch((err: unknown) => {
          setPackageErrors((current) => ({
            ...current,
            [shipment.id]: err instanceof Error ? err.message : 'Unable to load packages',
          }))
          setPackageLoadStatus((current) => ({ ...current, [shipment.id]: 'error' }))
        })
        .finally(() => dashboardPackageRequests.current.delete(shipment.id))
    })
  }, [activeView, shipments, packagesByShipment, packageLoadStatus])

  const shipmentById = new Map(shipments.map((shipment) => [shipment.id, shipment]))
  const productSummaries = new Map<string, ProductSummary>()
  for (const packages of Object.values(packagesByShipment)) {
    for (const shipmentPackage of packages) {
      if (availableOnly && shipmentPackage.customer_po_number) continue
      const shipment = shipmentById.get(shipmentPackage.shipment_id)
      if (!shipment) continue
      const key = JSON.stringify([
        shipment.destination,
        shipment.mill,
        shipmentPackage.product,
        shipmentPackage.grade,
        shipmentPackage.surface,
        shipmentPackage.thickness_mm,
        shipmentPackage.width_mm,
        shipmentPackage.length_mm,
      ])
      const summary = productSummaries.get(key) ?? {
        mill: shipment.mill,
        product: shipmentPackage.product,
        grade: shipmentPackage.grade,
        surface: shipmentPackage.surface,
        width_mm: shipmentPackage.width_mm,
        length_mm: shipmentPackage.length_mm,
        thickness_mm: shipmentPackage.thickness_mm,
        packageCount: 0,
        sheetCount: 0,
        statusCounts: {
          ordered: 0,
          in_transit: 0,
          arrived_port: 0,
          delivered: 0,
        },
      }
      summary.packageCount += 1
      summary.sheetCount += shipmentPackage.quantity
      summary.statusCounts[shipment.status] += 1
      productSummaries.set(key, summary)
    }
  }

  const destinationSummaries = new Map<string, ProductSummary[]>()
  if (!availableOnly) {
    for (const shipment of shipments) {
      if (!destinationSummaries.has(shipment.destination)) {
        destinationSummaries.set(shipment.destination, [])
      }
    }
  }
  for (const [key, summary] of productSummaries) {
    const destination = JSON.parse(key)[0] as string
    destinationSummaries.set(destination, [
      ...(destinationSummaries.get(destination) ?? []),
      summary,
    ])
  }
  const dashboardLoading = shipments.some((shipment) => (
    !packagesByShipment[shipment.id] && packageLoadStatus[shipment.id] !== 'error'
  ))
  const dashboardPackageError = shipments.some((shipment) => packageLoadStatus[shipment.id] === 'error')
  const dashboardPackageCount = [...productSummaries.values()]
    .reduce((total, summary) => total + summary.packageCount, 0)
  const dashboardSheetCount = [...productSummaries.values()]
    .reduce((total, summary) => total + summary.sheetCount, 0)

  function startEditing(shipment: Shipment) {
    setEditingShipment(shipment)
    setIsCreating(false)
    setSaveError('')
    setForm({
      container_number: shipment.container_number,
      bol_number: shipment.bol_number,
      mill: shipment.mill,
      price: shipment.price == null ? '' : String(shipment.price),
      price_currency: shipment.price_currency,
      destination: shipment.destination,
      order_date: shipment.order_date ?? '',
      eta: shipment.eta ?? '',
      status: shipment.status,
      fulfillment_type: shipment.fulfillment_type,
      warehouse_name: shipment.warehouse_name ?? '',
      notes: shipment.notes,
      gross_weight_kg: shipment.gross_weight_kg == null ? '' : String(shipment.gross_weight_kg),
      cbm: shipment.cbm == null ? '' : String(shipment.cbm),
    })
  }

  function startCreating() {
    setEditingShipment(null)
    setIsCreating(true)
    setSaveError('')
    setForm({
      container_number: '',
      bol_number: '',
      mill: '',
      price: '',
      price_currency: 'USD',
      destination: '',
      order_date: '',
      eta: '',
      status: 'ordered',
      fulfillment_type: 'client_pickup',
      warehouse_name: '',
      notes: '',
      gross_weight_kg: '',
      cbm: '',
    })
  }

  function updateForm<K extends keyof ShipmentForm>(field: K, value: ShipmentForm[K]) {
    setForm((current) => current ? { ...current, [field]: value } : current)
  }

  function closePackageDialog() {
    packageRequest.current?.abort()
    setEditingPackage(null)
    setAddingPackageTo(null)
    setPackageForm(null)
  }

  // replacePackage swaps in a newer copy of a pack and keeps its container's
  // purchased count in step.
  function replacePackage(previous: ShipmentPackage, updated: ShipmentPackage) {
    setPackagesByShipment((current) => ({
      ...current,
      [updated.shipment_id]: (current[updated.shipment_id] ?? []).map((shipmentPackage) => (
        shipmentPackage.id === updated.id ? updated : shipmentPackage
      )),
    }))
    setShipments((current) => current.map((shipment) => (
      shipment.id === updated.shipment_id
        ? {
            ...shipment,
            purchased_count: shipment.purchased_count
              + Number(updated.purchased)
              - Number(previous.purchased),
          }
        : shipment
    )))
  }

  // startEditingPackage fills the form from a fresh copy, not the list: the
  // ETag sent on save has to match the values the user was shown.
  async function startEditingPackage(listedPackage: ShipmentPackage) {
    packageRequest.current?.abort()
    const controller = new AbortController()
    packageRequest.current = controller
    setEditingPackage(listedPackage)
    setAddingPackageTo(null)
    setPackageForm(null)
    setPackageStale(false)
    setPackageSaveError('')

    let shipmentPackage: ShipmentPackage
    try {
      const response = await fetch(`/api/packages/${listedPackage.id}`, {
        signal: controller.signal,
      })
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string }
        throw new Error(body.error ?? `Request failed (${response.status})`)
      }
      shipmentPackage = await response.json()
      if (controller.signal.aborted) return
      setPackageETag(response.headers.get('ETag') ?? '')
    } catch (err) {
      if (!controller.signal.aborted) {
        setPackageSaveError(err instanceof Error ? err.message : 'Unable to load package')
      }
      return
    }

    replacePackage(listedPackage, shipmentPackage)
    setEditingPackage(shipmentPackage)
    setPackageForm({
      count: '1',
      pack_number: shipmentPackage.pack_number ?? '',
      product: shipmentPackage.product,
      grade: shipmentPackage.grade,
      surface: shipmentPackage.surface,
      width_mm: shipmentPackage.width_mm == null ? '' : String(shipmentPackage.width_mm),
      length_mm: shipmentPackage.length_mm == null ? '' : String(shipmentPackage.length_mm),
      thickness_mm: shipmentPackage.thickness_mm == null ? '' : String(shipmentPackage.thickness_mm),
      quantity: String(shipmentPackage.quantity),
      volume_m3: shipmentPackage.volume_m3 == null ? '' : String(shipmentPackage.volume_m3),
      weight_kg: shipmentPackage.weight_kg == null ? '' : String(shipmentPackage.weight_kg),
      customer_po_number: shipmentPackage.customer_po_number ?? '',
    })
  }

  function startAddingPackage(shipment: Shipment) {
    setEditingPackage(null)
    setAddingPackageTo(shipment)
    setPackageStale(false)
    setPackageSaveError('')
    const packages = packagesByShipment[shipment.id] ?? []
    const latestPackage = packages.reduce<ShipmentPackage | null>((latest, shipmentPackage) => (
      !latest || Date.parse(shipmentPackage.created_at) > Date.parse(latest.created_at)
        ? shipmentPackage
        : latest
    ), null)
    setPackageForm({
      count: '1',
      pack_number: '',
      product: latestPackage?.product ?? '',
      grade: latestPackage?.grade ?? '',
      surface: latestPackage?.surface ?? '',
      width_mm: latestPackage?.width_mm == null ? '' : String(latestPackage.width_mm),
      length_mm: latestPackage?.length_mm == null ? '' : String(latestPackage.length_mm),
      thickness_mm: latestPackage?.thickness_mm == null ? '' : String(latestPackage.thickness_mm),
      quantity: latestPackage ? String(latestPackage.quantity) : '1',
      volume_m3: '',
      weight_kg: '',
      customer_po_number: '',
    })
  }

  function updatePackageForm<K extends keyof PackageForm>(field: K, value: PackageForm[K]) {
    setPackageForm((current) => current ? { ...current, [field]: value } : current)
  }

  async function savePackage(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if ((!editingPackage && !addingPackageTo) || !packageForm) return
    const shipmentId = editingPackage?.shipment_id ?? addingPackageTo?.id
    if (!shipmentId) return

    setSavingPackage(true)
    setPackageSaveError('')
    const optionalNumber = (value: string) => value === '' ? null : Number(value)
    const payload = {
      pack_number: packageForm.pack_number || null,
      product: packageForm.product,
      grade: packageForm.grade,
      surface: packageForm.surface,
      width_mm: optionalNumber(packageForm.width_mm),
      length_mm: optionalNumber(packageForm.length_mm),
      thickness_mm: optionalNumber(packageForm.thickness_mm),
      quantity: Number(packageForm.quantity),
      volume_m3: optionalNumber(packageForm.volume_m3),
      weight_kg: optionalNumber(packageForm.weight_kg),
      customer_po_number: packageForm.customer_po_number || null,
    }
    const requestBody = editingPackage
      ? payload
      : { ...payload, count: Number(packageForm.count) }

    try {
      const response = await fetch(
        editingPackage
          ? `/api/packages/${editingPackage.id}`
          : `/api/shipments/${shipmentId}/packages`,
        {
        method: editingPackage ? 'PUT' : 'POST',
        headers: {
          'Content-Type': 'application/json',
          ...(editingPackage && { 'If-Match': packageETag }),
        },
        body: JSON.stringify(requestBody),
        },
      )
      if (response.status === 412) {
        setPackageStale(true)
        return
      }
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string }
        throw new Error(body.error ?? `Request failed (${response.status})`)
      }

      if (editingPackage) {
        const updatedPackage: ShipmentPackage = await response.json()
        replacePackage(editingPackage, updatedPackage)
      } else {
        const createdPackages: ShipmentPackage[] = await response.json()
        setPackagesByShipment((current) => ({
          ...current,
          [shipmentId]: [...(current[shipmentId] ?? []), ...createdPackages],
        }))
        setShipments((current) => current.map((shipment) => (
          shipment.id === shipmentId
            ? {
                ...shipment,
                package_count: shipment.package_count + createdPackages.length,
                purchased_count: shipment.purchased_count
                  + createdPackages.filter((shipmentPackage) => shipmentPackage.purchased).length,
              }
            : shipment
        )))
      }
      closePackageDialog()
    } catch (err) {
      setPackageSaveError(err instanceof Error ? err.message : 'Unable to save package')
    } finally {
      setSavingPackage(false)
    }
  }

  function toggleSort(key: ShipmentSortKey) {
    if (sortKey === key) {
      setSortDirection((current) => current === 'asc' ? 'desc' : 'asc')
    } else {
      setSortKey(key)
      setSortDirection('asc')
    }
  }

  async function saveShipment(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if ((!editingShipment && !isCreating) || !form) return

    setSaving(true)
    setSaveError('')
    const payload = {
      container_number: form.container_number,
      bol_number: form.bol_number,
      mill: form.mill,
      price: form.price === '' ? null : form.price,
      price_currency: form.price_currency,
      destination: form.destination,
      order_date: form.order_date || null,
      eta: form.eta || null,
      status: form.status,
      fulfillment_type: form.fulfillment_type,
      warehouse_name: form.warehouse_name || null,
      notes: form.notes,
      gross_weight_kg: form.gross_weight_kg === '' ? null : Number(form.gross_weight_kg),
      cbm: form.cbm === '' ? null : Number(form.cbm),
    }

    try {
      const response = await fetch(
        editingShipment ? `/api/shipments/${editingShipment.id}/` : '/api/shipments/',
        {
        method: editingShipment ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
        },
      )
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string }
        throw new Error(body.error ?? `Request failed (${response.status})`)
      }

      const savedShipment: Shipment = await response.json()
      if (editingShipment) {
        setShipments((current) => current.map((shipment) => (
          shipment.id === editingShipment.id
            ? { ...shipment, ...savedShipment, ...payload }
            : shipment
        )))
      } else {
        setShipments((current) => [...current, savedShipment])
      }
      setEditingShipment(null)
      setIsCreating(false)
      setForm(null)
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'Unable to save shipment')
    } finally {
      setSaving(false)
    }
  }

  async function deleteShipment() {
    if (!editingShipment) return
    const shipment = editingShipment
    if (!window.confirm(`Delete container ${shipment.container_number} and all of its packages? This action cannot be undone.`)) {
      return
    }

    setDeletingShipment(true)
    setSaveError('')
    try {
      const response = await fetch(`/api/shipments/${shipment.id}/`, { method: 'DELETE' })
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string }
        throw new Error(body.error ?? `Request failed (${response.status})`)
      }

      setShipments((current) => current.filter((item) => item.id !== shipment.id))
      setExpandedShipmentId((current) => current === shipment.id ? null : current)
      setPackagesByShipment((current) => {
        const { [shipment.id]: _packages, ...remaining } = current
        return remaining
      })
      setEditingShipment(null)
      setForm(null)
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'Unable to delete shipment')
    } finally {
      setDeletingShipment(false)
    }
  }

  async function deletePackage() {
    if (!editingPackage) return
    const shipmentPackage = editingPackage
    const packLabel = shipmentPackage.pack_number || shipmentPackage.id
    if (!window.confirm(`Delete package ${packLabel}? This action cannot be undone.`)) {
      return
    }

    setDeletingPackage(true)
    setPackageSaveError('')
    try {
      const response = await fetch(`/api/packages/${shipmentPackage.id}/`, { method: 'DELETE' })
      if (!response.ok) {
        const body = await response.json().catch(() => ({})) as { error?: string }
        throw new Error(body.error ?? `Request failed (${response.status})`)
      }

      setPackagesByShipment((current) => ({
        ...current,
        [shipmentPackage.shipment_id]: (current[shipmentPackage.shipment_id] ?? [])
          .filter((item) => item.id !== shipmentPackage.id),
      }))
      setShipments((current) => current.map((shipment) => (
        shipment.id === shipmentPackage.shipment_id
          ? {
              ...shipment,
              package_count: Math.max(0, shipment.package_count - 1),
              purchased_count: Math.max(
                0,
                shipment.purchased_count - Number(shipmentPackage.purchased),
              ),
            }
          : shipment
      )))
      closePackageDialog()
    } catch (err) {
      setPackageSaveError(err instanceof Error ? err.message : 'Unable to delete package')
    } finally {
      setDeletingPackage(false)
    }
  }

  return (
    <main className="shipments">
      <header className="shipments-header">
        <div>
          <p className="eyebrow">TRANSITLOG</p>
          <h1>{activeView === 'dashboard' ? 'Dashboard' : 'Shipments'}</h1>
        </div>
        <div className="shipments-header-tools">
          <nav className="view-switch" aria-label="Main view">
            <button
              type="button"
              aria-current={activeView === 'shipments' ? 'page' : undefined}
              onClick={() => setActiveView('shipments')}
            >
              Shipments
            </button>
            <button
              type="button"
              aria-current={activeView === 'dashboard' ? 'page' : undefined}
              onClick={() => setActiveView('dashboard')}
            >
              Dashboard
            </button>
          </nav>
          <button
            type="button"
            className="theme-toggle"
            aria-label={`Switch to ${theme === 'light' ? 'dark' : 'light'} mode`}
            aria-pressed={theme === 'dark'}
            onClick={() => setTheme((current) => current === 'light' ? 'dark' : 'light')}
          >
            {theme === 'light' ? '☾ Dark mode' : '☀ Light mode'}
          </button>
          <p className="shipment-count">
            {loading ? 'Loading shipments' : `${shipments.length} total`}
          </p>
          <button type="button" className="add-shipment-button" onClick={startCreating}>
            + Add shipment
          </button>
        </div>
      </header>

      {activeView === 'dashboard' ? (
        <section className="dashboard-view" aria-labelledby="dashboard-title">
          <div className="dashboard-heading">
            <div>
              <p className="eyebrow">SHIPMENT OVERVIEW</p>
              <h2 id="dashboard-title">Products by destination</h2>
            </div>
            <div className="dashboard-heading-tools">
              <div className="availability-switch" role="group" aria-label="Product availability">
                <button
                  type="button"
                  aria-pressed={!availableOnly}
                  onClick={() => setAvailableOnly(false)}
                >
                  All products
                </button>
                <button
                  type="button"
                  aria-pressed={availableOnly}
                  onClick={() => setAvailableOnly(true)}
                >
                  Available
                </button>
              </div>
              <p className="dashboard-status" role="status">
                {dashboardLoading ? 'Loading package details…' : `${destinationSummaries.size} destinations`}
              </p>
            </div>
          </div>
          <div className="dashboard-metrics" aria-label="Shipment totals">
            <div><span>Shipments</span><strong>{shipments.length.toLocaleString()}</strong></div>
            <div><span>Packages</span><strong>{dashboardPackageCount.toLocaleString()}</strong></div>
            <div><span>Sheets</span><strong>{dashboardSheetCount.toLocaleString()}</strong></div>
          </div>
          {error && <p className="request-message" role="alert">Could not load shipments: {error}</p>}
          {dashboardPackageError && (
            <p className="dashboard-warning" role="status">
              Some package details could not be loaded.
              <button type="button" onClick={() => {
                setPackageLoadStatus((current) => Object.fromEntries(
                  Object.entries(current).filter(([, status]) => status !== 'error'),
                ))
                setPackageErrors((current) => Object.fromEntries(
                  Object.entries(current).filter(([id]) => packageLoadStatus[id] !== 'error'),
                ))
              }}>
                Retry failed packages
              </button>
            </p>
          )}
          {destinationSummaries.size === 0 && !dashboardLoading ? (
            <p className="request-message">
              {availableOnly
                ? 'No available products found.'
                : 'No package details found for these shipments.'}
            </p>
          ) : (
            [...destinationSummaries.entries()]
              .sort(([left], [right]) => shipmentCollator.compare(left, right))
              .map(([destination, summaries]) => {
                const packages = summaries.reduce((total, summary) => total + summary.packageCount, 0)
                const sheets = summaries.reduce((total, summary) => total + summary.sheetCount, 0)
                return (
                  <section className="destination-section" key={destination || 'unassigned'}>
                    <header className="destination-header">
                      <h3>{destination || 'Unassigned destination'}</h3>
                      <p><strong>{packages.toLocaleString()}</strong> packs <span>·</span> <strong>{sheets.toLocaleString()}</strong> sheets</p>
                    </header>
                    <div className="shipment-table-wrap">
                      <table className="destination-table">
                        <thead>
                          <tr>
                            <th scope="col">Product</th>
                            <th scope="col">Grade</th>
                            <th scope="col">Surface</th>
                            <th scope="col">Dimensions (mm)</th>
                            <th scope="col">Mill</th>
                            <th scope="col">Packages</th>
                            <th scope="col">Sheets</th>
                          </tr>
                        </thead>
                        <tbody>
                          {summaries.length === 0 ? (
                            <tr><td colSpan={7}>No packages recorded.</td></tr>
                          ) : summaries
                            .sort((left, right) => shipmentCollator.compare(left.product, right.product)
                              || shipmentCollator.compare(left.grade, right.grade)
                              || shipmentCollator.compare(left.surface, right.surface)
                              || shipmentCollator.compare(left.mill, right.mill))
                            .map((summary) => {
                              const rowKey = JSON.stringify([
                                destination,
                                summary.mill,
                                summary.product,
                                summary.grade,
                                summary.surface,
                                summary.thickness_mm,
                                summary.width_mm,
                                summary.length_mm,
                              ])
                              const statusRowId = `product-status-${encodeURIComponent(rowKey)}`
                              const isExpanded = expandedProductKey === rowKey
                              return (
                                <Fragment key={rowKey}>
                                  <tr>
                                    <td>
                                      <button
                                        type="button"
                                        className="product-expand-button"
                                        aria-expanded={isExpanded}
                                        aria-controls={statusRowId}
                                        onClick={() => setExpandedProductKey((current) => (
                                          current === rowKey ? null : rowKey
                                        ))}
                                      >
                                        <span>{summary.product || '—'}</span>
                                        <span className="product-expand-indicator" aria-hidden="true">
                                          {isExpanded ? '−' : '+'}
                                        </span>
                                      </button>
                                    </td>
                                    <td>{summary.grade || '—'}</td>
                                    <td>{summary.surface || '—'}</td>
                                    <td>{[summary.thickness_mm, summary.width_mm, summary.length_mm]
                                      .map((dimension) => dimension ?? '—')
                                      .join(' × ')}</td>
                                    <td>{summary.mill || '—'}</td>
                                    <td>{summary.packageCount.toLocaleString()}</td>
                                    <td>{summary.sheetCount.toLocaleString()}</td>
                                  </tr>
                                  {isExpanded && (
                                    <tr className="product-status-row">
                                      <td colSpan={7}>
                                        <dl id={statusRowId} className="product-status-counts">
                                          {shipmentStatuses.map(({ key, label }) => (
                                            <div key={key}>
                                              <dt>{label}</dt>
                                              <dd>{summary.statusCounts[key].toLocaleString()}</dd>
                                            </div>
                                          ))}
                                        </dl>
                                      </td>
                                    </tr>
                                  )}
                                </Fragment>
                              )
                            })}
                        </tbody>
                      </table>
                    </div>
                  </section>
                )
              })
          )}
        </section>
      ) : error ? (
        <p className="request-message" role="alert">
          Could not load shipments: {error}
        </p>
      ) : loading ? (
        <p className="request-message" role="status">Loading shipments…</p>
      ) : shipments.length === 0 ? (
        <p className="request-message">No shipments found.</p>
      ) : (
        <div className="shipment-table-wrap">
          <table className="shipment-table">
            <thead>
              <tr>
                {sortColumns.map(({ key, label }) => (
                  <th
                    key={key}
                    scope="col"
                    aria-sort={sortKey === key
                      ? sortDirection === 'asc' ? 'ascending' : 'descending'
                      : 'none'}
                  >
                    <button type="button" className="sort-button" onClick={() => toggleSort(key)}>
                      <span>{label}</span>
                      <span className={sortKey === key ? 'sort-indicator active' : 'sort-indicator'} aria-hidden="true">
                        {sortKey === key ? sortDirection === 'asc' ? '↑' : '↓' : '↕'}
                      </span>
                    </button>
                  </th>
                ))}
                <th scope="col"><span className="visually-hidden">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {sortedShipments.map((shipment) => {
                const isExpanded = expandedShipmentId === shipment.id
                const toggleNotes = () => setExpandedShipmentId(isExpanded ? null : shipment.id)
                const packages = packagesByShipment[shipment.id]
                const packageStatus = packageLoadStatus[shipment.id]

                return (
                  <Fragment key={shipment.id}>
                    <tr
                      className="shipment-row"
                      tabIndex={0}
                      aria-expanded={isExpanded}
                      aria-controls={`shipment-notes-${shipment.id}`}
                      onClick={toggleNotes}
                      onKeyDown={(event) => {
                        if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                          event.preventDefault()
                          toggleNotes()
                        }
                      }}
                    >
                      <td className="container-number">{shipment.container_number}</td>
                      <td>{shipment.bol_number}</td>
                      <td>
                        <span className={`status status-${shipment.status}`}>
                          {shipment.status.replaceAll('_', ' ')}
                        </span>
                      </td>
                      <td>{shipment.mill}</td>
                      <td>{shipment.destination}</td>
                      <td>{shipment.eta || '—'}</td>
                      <td>
                        {shipment.price == null
                          ? '—'
                          : `${shipment.price_currency || 'USD'} ${Number(shipment.price).toLocaleString()}`}
                      </td>
                      <td className="shipment-actions">
                        <button
                          type="button"
                          className="edit-button"
                          aria-label={`Edit shipment ${shipment.container_number}`}
                          onClick={(event) => {
                            event.stopPropagation()
                            startEditing(shipment)
                          }}
                        >
                          Edit
                        </button>
                      </td>
                    </tr>
                    {isExpanded && (
                      <tr className="shipment-notes-row">
                        <td id={`shipment-notes-${shipment.id}`} colSpan={8}>
                          <div className="shipment-notes-content">
                            <dl className="shipment-extra-details">
                              <div>
                                <dt>Packages</dt>
                                <dd>{shipment.package_count}</dd>
                              </div>
                              <div>
                                <dt>Purchased Packages</dt>
                                <dd>{shipment.purchased_count}</dd>
                              </div>
                            </dl>
                            <strong>Notes</strong>
                            <p>{shipment.notes || 'No notes for this shipment.'}</p>
                            <section className="shipment-packages" aria-label={`Packages in ${shipment.container_number}`}>
                              <div className="package-section-header">
                                <h3>Packages</h3>
                                <button
                                  type="button"
                                  className="add-package-button"
                                  disabled={packageStatus !== 'loaded'}
                                  onClick={() => startAddingPackage(shipment)}
                                >
                                  + Add package
                                </button>
                              </div>
                              {packageStatus === 'error' ? (
                                <p className="package-error" role="alert">
                                  Could not load packages: {packageErrors[shipment.id]}
                                  {' '}
                                  <button type="button" onClick={() => {
                                    setPackageErrors((current) => {
                                      const { [shipment.id]: _error, ...remaining } = current
                                      return remaining
                                    })
                                    setPackageLoadStatus((current) => ({ ...current, [shipment.id]: 'loading' }))
                                    setPackageReload((current) => current + 1)
                                  }}>
                                    Retry
                                  </button>
                                </p>
                              ) : packages?.length ? (
                                <div className="package-table-wrap">
                                  <table className="package-table">
                                    <thead>
                                      <tr>
                                        <th scope="col">Pack number</th>
                                        <th scope="col">Product</th>
                                        <th scope="col">Grade</th>
                                        <th scope="col">Surface</th>
                                        <th scope="col">Dimensions (mm)</th>
                                        <th scope="col">Sheets</th>
                                        <th scope="col">Volume (m³)</th>
                                        <th scope="col">Weight (kg)</th>
                                        <th scope="col">Customer PO</th>
                                        <th scope="col"><span className="visually-hidden">Actions</span></th>
                                      </tr>
                                    </thead>
                                    <tbody>
                                      {packages.map((shipmentPackage) => (
                                        <tr
                                          key={shipmentPackage.id}
                                          className={shipmentPackage.purchased ? 'package-purchased' : undefined}
                                        >
                                          <td>{shipmentPackage.pack_number || '—'}</td>
                                          <td>{shipmentPackage.product || '—'}</td>
                                          <td>{shipmentPackage.grade || '—'}</td>
                                          <td>{shipmentPackage.surface || '—'}</td>
                                          <td>
                                            {[shipmentPackage.thickness_mm, shipmentPackage.width_mm, shipmentPackage.length_mm]
                                              .map((dimension) => dimension ?? '—')
                                              .join(' × ')}
                                          </td>
                                          <td>{shipmentPackage.quantity}</td>
                                          <td>{shipmentPackage.volume_m3 ?? '—'}</td>
                                          <td>{shipmentPackage.weight_kg ?? '—'}</td>
                                          <td>{shipmentPackage.customer_po_number || '—'}</td>
                                          <td>
                                            <button
                                              type="button"
                                              className="edit-button"
                                              aria-label={`Edit package ${shipmentPackage.pack_number || shipmentPackage.id}`}
                                              onClick={(event) => {
                                                event.stopPropagation()
                                                void startEditingPackage(shipmentPackage)
                                              }}
                                            >
                                              Edit
                                            </button>
                                          </td>
                                        </tr>
                                      ))}
                                    </tbody>
                                  </table>
                                </div>
                              ) : (
                                packages
                                  ? <p>No packages recorded for this container.</p>
                                  : <p role="status">Loading packages…</p>
                              )}
                            </section>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {(editingShipment || isCreating) && form && (
        <div className="edit-overlay" onMouseDown={(event) => {
          if (event.target === event.currentTarget && !saving && !deletingShipment) {
            setEditingShipment(null)
            setIsCreating(false)
            setForm(null)
          }
        }}>
          <section
            className="edit-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="edit-shipment-title"
          >
            <header className="edit-dialog-header">
              <div>
                <p className="eyebrow">SHIPMENT DETAILS</p>
                <h2 id="edit-shipment-title">{isCreating ? 'Add shipment' : 'Edit shipment'}</h2>
              </div>
              <button
                type="button"
                className="dialog-close"
                aria-label="Close edit shipment form"
                disabled={saving || deletingShipment}
                onClick={() => { setEditingShipment(null); setIsCreating(false); setForm(null) }}
              >
                ×
              </button>
            </header>

            <form className="edit-form" onSubmit={saveShipment}>
              <div className="edit-fields">
                <label>
                  Container number
                  <input required name="container_number" value={form.container_number} onChange={(event) => updateForm('container_number', event.target.value)} />
                </label>
                <label>
                  BOL number
                  <input required name="bol_number" value={form.bol_number} onChange={(event) => updateForm('bol_number', event.target.value)} />
                </label>
                <label>
                  Mill
                  <input name="mill" value={form.mill} onChange={(event) => updateForm('mill', event.target.value)} />
                </label>
                <label>
                  Destination
                  <input name="destination" value={form.destination} onChange={(event) => updateForm('destination', event.target.value)} />
                </label>
                <label>
                  Order date
                  <input type="date" name="order_date" value={form.order_date} onChange={(event) => updateForm('order_date', event.target.value)} />
                </label>
                <label>
                  ETA
                  <input type="date" name="eta" value={form.eta} onChange={(event) => updateForm('eta', event.target.value)} />
                </label>
                <label>
                  Status
                  <select value={form.status} onChange={(event) => updateForm('status', event.target.value as Shipment['status'])}>
                    <option value="ordered">Ordered</option>
                    <option value="in_transit">In transit</option>
                    <option value="arrived_port">Arrived at port</option>
                    <option value="delivered">Delivered</option>
                  </select>
                </label>
                <label>
                  Fulfillment
                  <select value={form.fulfillment_type} onChange={(event) => updateForm('fulfillment_type', event.target.value as Shipment['fulfillment_type'])}>
                    <option value="client_pickup">Client pickup</option>
                    <option value="warehouse_storage">Warehouse storage</option>
                  </select>
                </label>
                <label>
                  Price
                  <input type="number" step="any" name="price" value={form.price} onChange={(event) => updateForm('price', event.target.value)} />
                </label>
                <label>
                  Currency
                  <input name="price_currency" value={form.price_currency} onChange={(event) => updateForm('price_currency', event.target.value)} />
                </label>
                <label>
                  Warehouse name
                  <input required={form.fulfillment_type === 'warehouse_storage'} name="warehouse_name" value={form.warehouse_name} onChange={(event) => updateForm('warehouse_name', event.target.value)} />
                </label>
                <label>
                  Gross weight (kg)
                  <input type="number" min="0" step="any" name="gross_weight_kg" value={form.gross_weight_kg} onChange={(event) => updateForm('gross_weight_kg', event.target.value)} />
                </label>
                <label>
                  CBM
                  <input type="number" min="0" step="any" name="cbm" value={form.cbm} onChange={(event) => updateForm('cbm', event.target.value)} />
                </label>
                <label className="notes-field">
                  Notes
                  <textarea rows={3} value={form.notes} onChange={(event) => updateForm('notes', event.target.value)} />
                </label>
              </div>

              {saveError && <p className="form-error" role="alert">{saveError}</p>}

              <footer className="edit-form-actions">
                {editingShipment && (
                  <button
                    type="button"
                    className="delete-button"
                    disabled={saving || deletingShipment}
                    onClick={() => void deleteShipment()}
                  >
                    {deletingShipment ? 'Deleting…' : 'Delete shipment'}
                  </button>
                )}
                <button
                  type="button"
                  className="cancel-button"
                  disabled={saving || deletingShipment}
                  onClick={() => { setEditingShipment(null); setIsCreating(false); setForm(null) }}
                >
                  Cancel
                </button>
                <button type="submit" className="save-button" disabled={saving || deletingShipment}>
                  {saving ? 'Saving…' : deletingShipment ? 'Deleting…' : isCreating ? 'Create shipment' : 'Save changes'}
                </button>
              </footer>
            </form>
          </section>
        </div>
      )}
      {(editingPackage || addingPackageTo) && (
        <div className="edit-overlay" onMouseDown={(event) => {
          if (event.target === event.currentTarget && !savingPackage && !deletingPackage) {
            closePackageDialog()
          }
        }}>
          <section
            className="edit-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="edit-package-title"
          >
            <header className="edit-dialog-header">
              <div>
                <p className="eyebrow">PACKAGE DETAILS</p>
                <h2 id="edit-package-title">{addingPackageTo ? 'Add package' : 'Edit package'}</h2>
              </div>
              <button
                type="button"
                className="dialog-close"
                aria-label="Close edit package form"
                disabled={savingPackage || deletingPackage}
                onClick={closePackageDialog}
              >
                ×
              </button>
            </header>

            {packageForm ? (
              <form className="edit-form" onSubmit={savePackage}>
                <div className="edit-fields">
                  {addingPackageTo && (
                    <label>
                      Number of packages
                      <input
                        required
                        type="number"
                        min="1"
                        max="1000"
                        step="1"
                        value={packageForm.count}
                        onChange={(event) => updatePackageForm('count', event.target.value)}
                      />
                    </label>
                  )}
                  <label>
                    Pack number
                    <input
                      value={packageForm.pack_number}
                      onChange={(event) => updatePackageForm('pack_number', event.target.value)}
                    />
                  </label>
                  <label>
                    Product
                    <input value={packageForm.product} onChange={(event) => updatePackageForm('product', event.target.value)} />
                  </label>
                  <label>
                    Grade
                    <input value={packageForm.grade} onChange={(event) => updatePackageForm('grade', event.target.value)} />
                  </label>
                  <label>
                    Surface
                    <input value={packageForm.surface} onChange={(event) => updatePackageForm('surface', event.target.value)} />
                  </label>
                  <label>
                    Thickness (mm)
                    <input type="number" min="0" step="any" value={packageForm.thickness_mm} onChange={(event) => updatePackageForm('thickness_mm', event.target.value)} />
                  </label>
                  <label>
                    Width (mm)
                    <input type="number" min="0" step="any" value={packageForm.width_mm} onChange={(event) => updatePackageForm('width_mm', event.target.value)} />
                  </label>
                  <label>
                    Length (mm)
                    <input type="number" min="0" step="any" value={packageForm.length_mm} onChange={(event) => updatePackageForm('length_mm', event.target.value)} />
                  </label>
                  <label>
                    Sheets per pack
                    <input required type="number" min="1" step="1" value={packageForm.quantity} onChange={(event) => updatePackageForm('quantity', event.target.value)} />
                  </label>
                  <label>
                    Volume (m³)
                    <input type="number" min="0" step="any" value={packageForm.volume_m3} onChange={(event) => updatePackageForm('volume_m3', event.target.value)} />
                  </label>
                  <label>
                    Weight (kg)
                    <input type="number" min="0" step="any" value={packageForm.weight_kg} onChange={(event) => updatePackageForm('weight_kg', event.target.value)} />
                  </label>
                  <label>
                    Customer PO number
                    <input value={packageForm.customer_po_number} onChange={(event) => updatePackageForm('customer_po_number', event.target.value)} />
                  </label>
                </div>
                {packageStale && editingPackage && (
                  <p className="form-error" role="alert">
                    This package was changed after you opened it, so your changes were not saved.
                    {' '}
                    <button type="button" onClick={() => void startEditingPackage(editingPackage)}>
                      Discard my changes and load the latest
                    </button>
                  </p>
                )}
                {packageSaveError && <p className="form-error" role="alert">{packageSaveError}</p>}
                <footer className="edit-form-actions">
                  {editingPackage && (
                    <button
                      type="button"
                      className="delete-button"
                      disabled={savingPackage || deletingPackage}
                      onClick={() => void deletePackage()}
                    >
                      {deletingPackage ? 'Deleting…' : 'Delete package'}
                    </button>
                  )}
                  <button
                    type="button"
                    className="cancel-button"
                    disabled={savingPackage || deletingPackage}
                    onClick={closePackageDialog}
                  >
                    Cancel
                  </button>
                  <button type="submit" className="save-button" disabled={savingPackage || deletingPackage || packageStale}>
                    {savingPackage ? 'Saving…' : deletingPackage ? 'Deleting…' : addingPackageTo ? 'Add package' : 'Save changes'}
                  </button>
                </footer>
              </form>
            ) : packageSaveError ? (
              <div className="edit-form">
                <p className="form-error" role="alert">Could not load package: {packageSaveError}</p>
              </div>
            ) : (
              <div className="edit-form">
                <p className="request-message" role="status">Loading package…</p>
              </div>
            )}
          </section>
        </div>
      )}
    </main>
  )
}

export default App
