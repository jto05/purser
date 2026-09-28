import { useEffect, useState } from 'react'
import './App.css'

type Shipment = {
  id: string
  bol_number: string
  item_product: string
  mill: string
  destination: string
  eta: string
  status: string
  price?: number
  price_currency?: string
}

function App() {
  const [shipments, setShipments] = useState<Shipment[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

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
        const data: Shipment[] = await response.json()
        setShipments(data)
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

  return (
    <main className="shipments">
      <header className="shipments-header">
        <div>
          <p className="eyebrow">TRANSITLOG</p>
          <h1>Shipments</h1>
        </div>
        <p className="shipment-count">
          {loading ? 'Loading shipments' : `${shipments.length} total`}
        </p>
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
                <th scope="col">BOL number</th>
                <th scope="col">Product</th>
                <th scope="col">Mill</th>
                <th scope="col">Destination</th>
                <th scope="col">ETA</th>
                <th scope="col">Status</th>
                <th scope="col">Price</th>
              </tr>
            </thead>
            <tbody>
              {shipments.map((shipment) => (
                <tr key={shipment.id}>
                  <td className="bol-number">{shipment.bol_number}</td>
                  <td>{shipment.item_product}</td>
                  <td>{shipment.mill}</td>
                  <td>{shipment.destination}</td>
                  <td>{shipment.eta}</td>
                  <td>
                    <span className={`status status-${shipment.status}`}>
                      {shipment.status.replaceAll('_', ' ')}
                    </span>
                  </td>
                  <td>
                    {shipment.price == null
                      ? '—'
                      : `${shipment.price_currency ?? 'USD'} ${shipment.price.toLocaleString()}`}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </main>
  )
}

export default App
