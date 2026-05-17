document.addEventListener('DOMContentLoaded', function() {
    if (typeof itemId === 'undefined') {
        return;
    }

    var currentPriceEl = document.getElementById('currentPrice');
    var minBidEl = document.getElementById('minBid');
    var bidPriceInput = document.getElementById('bid_price');
    var statusBadgeEl = document.getElementById('statusBadge');
    var bidHistoryEl = document.getElementById('bidHistory');
    var bidForm = document.getElementById('bidForm');

    function updateItemStatus(data) {
        if (currentPriceEl) {
            currentPriceEl.textContent = '¥' + parseFloat(data.current_price).toFixed(2);
        }

        if (minBidEl && bidPriceInput) {
            var currentPrice = parseFloat(data.current_price);
            var minBid = currentPrice;
            if (currentPrice !== startPrice && bidIncrement > 0) {
                minBid = currentPrice + bidIncrement;
            }
            minBidEl.textContent = minBid.toFixed(2);
            bidPriceInput.min = minBid;
            if (parseFloat(bidPriceInput.value) < minBid) {
                bidPriceInput.value = minBid;
            }
        }

        if (statusBadgeEl) {
            statusBadgeEl.className = 'status-badge-large status-' + data.status;
            var statusText = '';
            switch (data.status) {
                case 'pending':
                    statusText = '待开拍';
                    break;
                case 'active':
                    statusText = '竞拍中';
                    break;
                case 'sold':
                    statusText = '已成交';
                    break;
                default:
                    statusText = '流拍';
            }
            statusBadgeEl.textContent = statusText;
        }

        if (data.status === 'sold' && bidForm) {
            bidForm.style.display = 'none';
        }
    }

    function updateBidHistory(bids) {
        if (!bidHistoryEl) return;

        bidHistoryEl.innerHTML = '';
        bids.forEach(function(bid) {
            var tr = document.createElement('tr');
            tr.innerHTML = `
                <td>${bid.bid_time}</td>
                <td>${bid.username}</td>
                <td class="bid-amount">¥${parseFloat(bid.bid_price).toFixed(2)}</td>
            `;
            bidHistoryEl.appendChild(tr);
        });
    }

    function fetchUpdates() {
        fetch('/api/item/' + itemId)
            .then(function(response) {
                if (!response.ok) {
                    throw new Error('Network response was not ok');
                }
                return response.json();
            })
            .then(function(data) {
                updateItemStatus(data);
            })
            .catch(function(error) {
                console.error('Error fetching item data:', error);
            });

        fetch('/api/bids/' + itemId)
            .then(function(response) {
                if (!response.ok) {
                    throw new Error('Network response was not ok');
                }
                return response.json();
            })
            .then(function(bids) {
                updateBidHistory(bids);
            })
            .catch(function(error) {
                console.error('Error fetching bids:', error);
            });
    }

    if (itemStatus === 'active') {
        fetchUpdates();
        setInterval(fetchUpdates, 3000);
    }

    if (bidForm) {
        bidForm.addEventListener('submit', function(e) {
            var bidPrice = parseFloat(bidPriceInput.value);
            var currentPrice = parseFloat(currentPriceEl.textContent.replace('¥', ''));
            var minBid = currentPrice;
            if (currentPrice !== startPrice && bidIncrement > 0) {
                minBid = currentPrice + bidIncrement;
            }

            if (bidPrice < minBid) {
                e.preventDefault();
                alert('出价必须至少为 ¥' + minBid.toFixed(2));
                return false;
            }
        });
    }
});
