import { Fragment, useEffect, useState } from 'react'
import './App.css'

type Shipment = {
  id: string
  container_number: string
  bol_number: string
  item_product: string
  mill: string
  price?: number | null
  price_currency: string
  destination: string
  order_date: string | null
  eta: string | null
  status: 'ordered' | 'in_transit' | 'arrived_port' | 'delivered'
  client_purchased: boolean
  customer_po_number?: string | null
  fulfillment_type: 'client_pickup' | 'warehouse_storage'
  warehouse_name?: string | null
  notes: string
  total_containers?: number | null
  total_gross_weight_kg?: number | null
  total_cbm?: number | null
  created_at?: string
  updated_at?: string
}

type ShipmentSortKey = 'container_number' | 'mill' | 'destination' | 'eta' | 'status' | 'price' | 'fulfillment_type'
type SortDirection = 'asc' | 'desc'
type Theme = 'light' | 'dark'

const sortColumns: { key: ShipmentSortKey; label: string }[] = [
  { key: 'container_number', label: 'Container number' },
  { key: 'status', label: 'Status' },
  { key: 'mill', label: 'Mill' },
  { key: 'destination', label: 'Destination' },
  { key: 'eta', label: 'ETA' },
  { key: 'price', label: 'Price' },
  { key: 'fulfillment_type', label: 'Fulfillment' },
]

const shipmentCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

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
  if (typeof leftValue === 'number' && typeof rightValue === 'number') {
    comparison = leftValue - rightValue
  } else {
    comparison = shipmentCollator.compare(String(leftValue), String(rightValue))
  }
  return direction === 'asc' ? comparison : -comparison
}

type ShipmentForm = {
  container_number: string
  bol_number: string
  item_product: string
  mill: string
  price: string
  price_currency: string
  destination: string
  order_date: string
  eta: string
  status: Shipment['status']
  client_purchased: boolean
  customer_po_number: string
  fulfillment_type: Shipment['fulfillment_type']
  warehouse_name: string
  notes: string
  total_containers: string
  total_gross_weight_kg: string
  total_cbm: string
}

function App() {
  const [theme, setTheme] = useState<Theme>(() => {
    const savedTheme = localStorage.getItem('transitlog-theme')
    if (savedTheme === 'light' || savedTheme === 'dark') return savedTheme
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  })
  const [shipments, setShipments] = useState<Shipment[]>([])
  const [shipmentTotal, setShipmentTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [editingShipment, setEditingShipment] = useState<Shipment | null>(null)
  const [isCreating, setIsCreating] = useState(false)
  const [form, setForm] = useState<ShipmentForm | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [expandedShipmentId, setExpandedShipmentId] = useState<string | null>(null)
  const [sortKey, setSortKey] = useState<ShipmentSortKey>('container_number')
  const [sortDirection, setSortDirection] = useState<SortDirection>('asc')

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
        const response = await fetch('/api/shipments/', {
          signal: controller.signal,
        })
        if (!response.ok) {
          throw new Error(`Request failed (${response.status})`)
        }
        const data: { items: Shipment[]; total: number } = await response.json()
        setShipments(data.items)
        setShipmentTotal(data.total)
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

  function startEditing(shipment: Shipment) {
    setEditingShipment(shipment)
    setIsCreating(false)
    setSaveError('')
    setForm({
      container_number: shipment.container_number,
      bol_number: shipment.bol_number,
      item_product: shipment.item_product,
      mill: shipment.mill,
      price: shipment.price == null ? '' : String(shipment.price),
      price_currency: shipment.price_currency,
      destination: shipment.destination,
      order_date: shipment.order_date ?? '',
      eta: shipment.eta ?? '',
      status: shipment.status,
      client_purchased: shipment.client_purchased,
      customer_po_number: shipment.customer_po_number ?? '',
      fulfillment_type: shipment.fulfillment_type,
      warehouse_name: shipment.warehouse_name ?? '',
      notes: shipment.notes,
      total_containers: shipment.total_containers == null ? '' : String(shipment.total_containers),
      total_gross_weight_kg: shipment.total_gross_weight_kg == null ? '' : String(shipment.total_gross_weight_kg),
      total_cbm: shipment.total_cbm == null ? '' : String(shipment.total_cbm),
    })
  }

  function startCreating() {
    setEditingShipment(null)
    setIsCreating(true)
    setSaveError('')
    setForm({
      container_number: '',
      bol_number: '',
      item_product: '',
      mill: '',
      price: '',
      price_currency: 'USD',
      destination: '',
      order_date: '',
      eta: '',
      status: 'ordered',
      client_purchased: false,
      customer_po_number: '',
      fulfillment_type: 'client_pickup',
      warehouse_name: '',
      notes: '',
      total_containers: '',
      total_gross_weight_kg: '',
      total_cbm: '',
    })
  }

  function updateForm<K extends keyof ShipmentForm>(field: K, value: ShipmentForm[K]) {
    setForm((current) => current ? { ...current, [field]: value } : current)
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
      item_product: form.item_product,
      mill: form.mill,
      price: form.price === '' ? null : Number(form.price),
      price_currency: form.price_currency,
      destination: form.destination,
      order_date: form.order_date || null,
      eta: form.eta || null,
      status: form.status,
      client_purchased: form.client_purchased,
      customer_po_number: form.customer_po_number || null,
      fulfillment_type: form.fulfillment_type,
      warehouse_name: form.warehouse_name || null,
      notes: form.notes,
      total_containers: form.total_containers === '' ? null : Number(form.total_containers),
      total_gross_weight_kg: form.total_gross_weight_kg === '' ? null : Number(form.total_gross_weight_kg),
      total_cbm: form.total_cbm === '' ? null : Number(form.total_cbm),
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
        setShipmentTotal((current) => current + 1)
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

  return (
    <main className="shipments">
      <header className="shipments-header">
        <div>
          <p className="eyebrow">TRANSITLOG</p>
          <h1>Shipments</h1>
        </div>
        <div className="shipments-header-tools">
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
            {loading ? 'Loading shipments' : `${shipmentTotal} total`}
          </p>
          <button type="button" className="add-shipment-button" onClick={startCreating}>
            + Add shipment
          </button>
        </div>
      </header>

      {error ? (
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
                          : `${shipment.price_currency || 'USD'} ${shipment.price.toLocaleString()}`}
                      </td>
                      <td>
                        {shipment.fulfillment_type === 'client_pickup'
                          ? 'Client pickup'
                          : 'Warehouse storage'}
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
                            <strong>Notes</strong>
                            <p>{shipment.notes || 'No notes for this shipment.'}</p>
                            <dl className="shipment-extra-details">
                              <div>
                                <dt>BOL Number</dt>
                                <dd>{shipment.bol_number}</dd>
                              </div>
                              <div>
                                <dt>Customer PO Number</dt>
                                <dd>{shipment.customer_po_number || '—'}</dd>
                              </div>
                              <div>
                                <dt>Total Containers</dt>
                                <dd>{shipment.total_containers ?? '—'}</dd>
                              </div>
                              <div>
                                <dt>Gross Weight</dt>
                                <dd>{shipment.total_gross_weight_kg == null ? '—' : `${shipment.total_gross_weight_kg.toLocaleString()} kg`}</dd>
                              </div>
                              <div>
                                <dt>Total CBM</dt>
                                <dd>{shipment.total_cbm ?? '—'}</dd>
                              </div>
                            </dl>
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
          if (event.target === event.currentTarget && !saving) {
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
                disabled={saving}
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
                  Product
                  <input name="item_product" value={form.item_product} onChange={(event) => updateForm('item_product', event.target.value)} />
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
                  Customer PO number
                  <input name="customer_po_number" value={form.customer_po_number} onChange={(event) => updateForm('customer_po_number', event.target.value)} />
                </label>
                <label>
                  Warehouse name
                  <input name="warehouse_name" value={form.warehouse_name} onChange={(event) => updateForm('warehouse_name', event.target.value)} />
                </label>
                <label>
                  Total containers
                  <input type="number" step="1" name="total_containers" value={form.total_containers} onChange={(event) => updateForm('total_containers', event.target.value)} />
                </label>
                <label>
                  Gross weight (kg)
                  <input type="number" step="any" name="total_gross_weight_kg" value={form.total_gross_weight_kg} onChange={(event) => updateForm('total_gross_weight_kg', event.target.value)} />
                </label>
                <label>
                  Total CBM
                  <input type="number" step="any" name="total_cbm" value={form.total_cbm} onChange={(event) => updateForm('total_cbm', event.target.value)} />
                </label>
                <label className="checkbox-field">
                  <input type="checkbox" checked={form.client_purchased} onChange={(event) => updateForm('client_purchased', event.target.checked)} />
                  Client purchased
                </label>
                <label className="notes-field">
                  Notes
                  <textarea rows={3} value={form.notes} onChange={(event) => updateForm('notes', event.target.value)} />
                </label>
              </div>

              {saveError && <p className="form-error" role="alert">{saveError}</p>}

              <footer className="edit-form-actions">
                <button
                  type="button"
                  className="cancel-button"
                  disabled={saving}
                  onClick={() => { setEditingShipment(null); setIsCreating(false); setForm(null) }}
                >
                  Cancel
                </button>
                <button type="submit" className="save-button" disabled={saving}>
                  {saving ? 'Saving…' : isCreating ? 'Create shipment' : 'Save changes'}
                </button>
              </footer>
            </form>
          </section>
        </div>
      )}
    </main>
  )
}

export default App
