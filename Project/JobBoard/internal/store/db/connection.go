package db

func (q *Queries) Connection() DBTX {
	return q.db
}
